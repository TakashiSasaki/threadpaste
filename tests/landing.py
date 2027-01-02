"""Exercise the public landing page with a synthetic origin and no backend."""

import os
from pathlib import Path
import re
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright

ROOT = Path(__file__).resolve().parents[1] / "landing"
CADDY = (ROOT.parent / "deploy/landing.caddy").read_text(encoding="utf-8")
[CSP] = re.findall(r'^\s*Content-Security-Policy\s+"([^"]+)"', CADDY, re.M)
ORIGIN = "https://mcp.example"
FILES = {"/": "index.html", "/style.css": "style.css", "/site.js": "site.js",
         "/favicon.svg": "favicon.svg"}
WIDTHS = (320, 360, 375, 390, 480, 620, 621, 768, 800, 801, 960, 1000, 1001, 1200, 1440)
TOOLS = {"list_boards", "board_status", "list_threads", "read_entry", "search_posts", "create_thread", "reply"}


def layout(page, width):
    page.set_viewport_size({"width": width, "height": 840})
    assert page.evaluate("document.documentElement.scrollWidth <= innerWidth"), width
    assert page.locator("h1").evaluate(
        "el => el.offsetHeight <= parseFloat(getComputedStyle(el).lineHeight) * 2 + 1"
    ), width


def check(browser, origin, javascript, *, intercept):
    ctx = browser.new_context(java_script_enabled=javascript, locale="ja-JP",
                              service_workers="block", permissions=["clipboard-read", "clipboard-write"])
    page = ctx.new_page()
    errors = []
    page.on("pageerror", lambda error: errors.append(str(error)))
    page.on("console", lambda msg: errors.append(msg.text) if msg.type == "error" else None)

    def serve(route):
        request = route.request
        parsed = urlsplit(request.url)
        if (request.method != "GET" or request.url != origin + parsed.path
                or parsed.path not in FILES):
            errors.append("Unexpected network access")
            route.abort()
        elif intercept:
            route.fulfill(path=ROOT / FILES[parsed.path],
                          headers={"Content-Security-Policy": CSP})
        else:
            route.continue_()

    page.route("**/*", serve)
    page.goto(origin + "/", wait_until="networkidle")
    assert page.title().startswith("Threadpaste MCP")
    assert page.locator('meta[name="caddy-directory"]').get_attribute("content") in ("public", "private")
    assert set(page.locator("dt").all_text_contents()) == TOOLS
    body = page.locator("body").inner_text()
    assert "認証不要" in body and "WebMCP" in body and "OAuth" not in body
    assert not page.locator("form, input, iframe").count()
    assert page.locator("#url").inner_text() == (origin + "/mcp" if javascript else "/mcp")
    assert page.locator("#search").is_visible()
    for width in WIDTHS:
        layout(page, width)
    if javascript:
        for width in (320, 830, 1200):
            layout(page, width)
            for panel in ("status", "threads", "search"):
                button = page.locator(f'button[aria-controls="{panel}"]')
                button.click()
                assert button.get_attribute("aria-pressed") == "true"
                assert page.locator("#examples > div:visible").count() == 1
                assert page.locator(f"#{panel}").is_visible()
                assert page.locator(f"#{panel} code").inner_text() in TOOLS
                page.locator('[data-copy="prompt"]').click()
                expect(page.locator("#notice")).to_contain_text("依頼文")
                assert page.evaluate("navigator.clipboard.readText()") == page.locator(
                    f"#{panel} .prompt"
                ).inner_text(), (panel, width)
                layout(page, width)
        page.locator(".primary").click()
        assert page.url == origin + "/#connect"
        copy = page.locator('[data-copy="url"]')
        copy.click()
        expect(page.locator("#notice")).to_contain_text("URL")
        assert page.evaluate("navigator.clipboard.readText()") == origin + "/mcp"
        page.evaluate("Object.defineProperty(navigator, 'clipboard', {value: undefined})")
        copy.click()
        assert page.evaluate("getSelection().toString()") == origin + "/mcp"
        page.locator('button[aria-controls="status"]').click()
        page.locator('[data-copy="prompt"]').click()
        assert page.evaluate("getSelection().toString()") == page.locator("#status .prompt").inner_text()
    else:
        assert page.locator("button:visible").count() == 0
        assert "/mcp" in page.locator("#connect").inner_text()
    assert not errors, errors
    ctx.close()
    print("PASS", len(WIDTHS), "widths, JS", javascript, "and no API or external requests")


if __name__ == "__main__":
    with sync_playwright() as p:
        browser = p.chromium.launch(executable_path=os.environ.get("CHROMIUM"))
        for javascript in (False, True):
            check(browser, ORIGIN, javascript, intercept=True)
        browser.close()
