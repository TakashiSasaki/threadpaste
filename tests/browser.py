"""Exercise the reader consent flow against a disposable board, entirely locally."""

import argparse
from contextlib import contextmanager
import os
from pathlib import Path
import signal
import subprocess
import tempfile

from playwright.sync_api import expect, sync_playwright


@contextmanager
def board(binary):
    with tempfile.TemporaryDirectory() as tmp:
        args = [str(binary.resolve()), "-db", str(Path(tmp) / "test.db"), "-listen", "127.0.0.1:0"]
        with subprocess.Popen(args, stderr=subprocess.PIPE, text=True) as proc:
            try:
                line = proc.stderr.readline().strip()
                assert "listening on 127.0.0.1:" in line, line
                yield "http://" + line.split()[-1]
            finally:
                if proc.poll() is None:
                    proc.send_signal(signal.SIGINT)
                    try:
                        proc.wait(timeout=10)
                    except subprocess.TimeoutExpired:
                        proc.kill()


def check_thread_header(page):
    # The search shortcut shares the first row with the board name on threads.
    original = page.viewport_size
    for width in (320, 375, 381, 390, 411, 440, 441, 640, 781, 901):
        page.set_viewport_size({"width": width, "height": original["height"]})
        expect(page.locator(".nav-search")).to_be_visible()
        assert page.locator(".wordmark").evaluate("""node => {
            const name = document.createRange()
            name.selectNodeContents(node.firstChild)
            const nav = document.querySelector(".bar nav").getBoundingClientRect()
            return name.getClientRects().length === 1 && node.getBoundingClientRect().right <= nav.left
        }"""), width
    page.set_viewport_size(original)


def check(browser, base, js):
    image = "https://pictures.example.org/f.png?v=1&n=2"
    extra = "https://example.org/another.jpg"
    requests = []
    choices = []
    context = browser.new_context(java_script_enabled=js, locale="ja-JP", viewport={"width": 390, "height": 840})
    page = context.new_page()
    page.set_default_timeout(5000)

    def intercept(route):
        req = route.request
        if req.url.startswith(base + "/"):
            if req.method == "POST" and "/p/" in req.url and "/comments" not in req.url:
                choices.append(req.post_data)
            route.continue_()
            return
        requests.append((req.url, req.all_headers()))
        if req.url == image:
            route.fulfill(content_type="image/png", body=sample, headers={"Cache-Control": "no-store"})
        else:
            route.abort()

    context.route("**/*", intercept)
    page.goto(base + "/new")
    sample = page.locator("h1").screenshot()
    title = "検索と画像" + ("有効" if js else "無効")
    page.locator("[name=title]").fill(title)
    page.locator("select").select_option("markdown")
    page.locator("textarea").fill(f"前の文章\n\n![見出し]({image})\n\n続きの文章")
    page.locator("[name=image_url]").fill(extra)
    page.locator("button.action").click()
    expect(page.locator("#r1 .picture")).to_have_count(2)
    thread = page.url
    check_thread_header(page)
    assert page.locator("#name-hint").is_visible() == js
    assert not page.locator("#forget-name").is_visible()

    page.goto(base + "/")
    page.get_by_label("検索語").fill(title)
    page.get_by_role("button", name="検索", exact=True).click()
    expect(page.locator(".results mark").first).to_have_text(title)
    assert page.url == base + "/search"
    page.locator(".results .rowlink").first.click()
    expect(page.locator("#r1 .picture")).to_have_count(2)
    assert not requests
    assert not page.locator("img, iframe").count()

    draft = "送信していないコメント"
    page.locator("textarea").fill(draft)
    block = page.locator("#image-1-1")
    block.get_by_text("URLを確認").click()
    expect(block.locator(".address code")).to_be_visible()
    expect(block.locator(".address code")).to_have_text(image)
    assert not requests
    block.get_by_role("button", name="画像を表示").click()
    target = block.frame_locator("iframe") if js else block
    img = target.locator("img")
    expect(img).to_be_visible()
    expect(img).to_have_attribute("src", image)
    if js:
        expect(block.locator(".field-hint")).to_be_empty()
    else:
        page.wait_for_load_state("load")
    assert img.evaluate("n => n.complete && n.naturalWidth > 0")
    assert choices == ["image=1-1"], choices
    assert len(requests) == 1 and requests[0][0] == image, requests
    assert not {"referer", "origin"}.intersection(requests[0][1])
    assert page.evaluate("document.documentElement.scrollWidth <= innerWidth")
    shared = page.url
    if js:
        page.locator("#write [name=name]").fill("通りすがり")
        page.locator("#write [name=sage]").check()
        page.locator("#write [name=image_url]").fill(extra)
        page.locator("#r1 .respond").click()
        expect(page.locator("textarea")).to_have_value(draft + "\n>>1\n")
        expect(page.locator("#write [name=name]")).to_have_value("通りすがり")
        expect(page.locator("#write [name=sage]")).to_be_checked()
        expect(page.locator("#write [name=image_url]")).to_have_value(extra)
        expect(img).to_be_visible()
        page.locator("textarea").fill(draft)
    block.get_by_role("button" if js else "link", name="画像を隠す").click()
    expect(block.get_by_role("button", name="画像を表示")).to_be_visible()
    if js:
        expect(page.locator("textarea")).to_have_value(draft)
        assert shared == thread + "#r1"
    for url in (shared, thread + "?view=inline&image=1-1"):
        page.goto(url)
        assert not page.locator("img, iframe").count()
    assert len(requests) == 1 and not context.cookies()
    name = page.locator("#write [name=name]")
    if js:
        expect(name).to_have_value("通りすがり")
        assert page.evaluate("Object.values(localStorage)") == ["通りすがり"]
    else:
        name.fill("通りすがり")
    page.locator("textarea").fill("コメント本文")
    page.locator("#write button.action").click()
    expect(page.locator("#r2")).to_be_visible()
    expect(page.locator("#r2 .name")).to_have_text("通りすがり")
    expect(name).to_have_value("通りすがり" if js else "")
    if js:
        expect(page.locator("#forget-name")).to_be_visible()
        page.locator("#forget-name").click()
        expect(name).to_have_value("")
        assert page.evaluate("localStorage.length") == 0
        page.reload()
        expect(name).to_have_value("")

    page.locator("textarea").fill("書きかけ")
    page.locator("#r1 .respond").click()
    page.locator("#r2 .respond").click()
    if js:
        expect(page.locator("textarea")).to_have_value("書きかけ\n>>1\n>>2\n")
        page.locator("textarea").fill("字" * 2048)
        page.locator("#r1 .respond").click()
        expect(page.locator("textarea")).to_have_value("字" * 2048)
        expect(page.locator("#reply-hint")).to_contain_text("上限")
    else:
        expect(page.locator("textarea")).to_have_value(">>2\n")
    assert len(requests) == 1
    context.close()
    if js:
        blocked_storage(browser, thread)


def blocked_storage(browser, thread):
    errors = []
    # Storage restrictions must not stop an ordinary form submission.
    ctx = browser.new_context(service_workers="block")
    ctx.add_init_script("""Object.defineProperty(window, "localStorage", {get() {
        throw new DOMException("Blocked", "SecurityError");
    }});""")
    page = ctx.new_page()
    page.set_default_timeout(5000)
    page.on("pageerror", lambda error: errors.append(str(error)))
    page.goto(thread)
    expect(page.locator("#name-hint")).to_contain_text("利用できません")
    page.locator('#write [name="name"]').fill("読者")
    page.locator("#write textarea").fill("保存なし")
    page.locator("#write button.action").click()
    assert page.locator("#r3 .name").inner_text() == "読者"
    assert not errors
    ctx.close()


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    parser.add_argument("--browser", choices=("chromium", "firefox", "webkit"), default="chromium")
    args = parser.parse_args()
    with board(args.binary) as origin, sync_playwright() as pw:
        browser = getattr(pw, args.browser).launch(executable_path=os.environ.get(args.browser.upper()))
        for enabled in (False, True):
            check(browser, origin, enabled)
            print(f"{args.browser} JavaScript={enabled} OK")
        browser.close()
