"""Check a Threadpaste HTTPS front page with a disposable Chromium profile.

Run with Playwright's full Chromium in a graphical session or under xvfb-run.
Only the test browser's offline state, profile, and installed apps are changed.
"""
import argparse
import os
import tempfile
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright


def check(ctx, url):
    page = ctx.new_page()
    page.set_default_timeout(15000)
    cdp = ctx.new_cdp_session(page)
    errors = []
    page.on("pageerror", lambda e: errors.append(str(e)))
    response = page.goto(url)
    assert response.ok and page.url == url
    assert page.evaluate("window.isSecureContext")
    expect(page.locator("#install")).to_be_visible()
    expect(page.locator("#installed")).to_be_hidden()
    page.wait_for_function("navigator.serviceWorker.getRegistration().then(r => !!r?.active)")
    assert not cdp.send("Page.getAppManifest")["errors"]
    issues = cdp.send("Page.getInstallabilityErrors")["installabilityErrors"]
    assert not issues, issues
    app = {"manifestId": url}
    cdp.send("PWA.install", {**app, "installUrlOrBundleUrl": url})
    try:
        cdp.send("PWA.changeAppUserSettings", {**app, "displayMode": "standalone"})
        page.reload()
        expect(page.locator("#installed")).to_have_text("✓ インストール済み")
        expect(page.locator("#installed")).to_be_visible()
        expect(page.locator("#install")).to_be_hidden()
        with ctx.expect_page(timeout=15000) as launch:
            cdp.send("PWA.launch", app)
        window = launch.value
        window.wait_for_load_state("domcontentloaded")
        assert window.url == url
        assert window.evaluate("matchMedia('(display-mode: standalone)').matches")
        expect(window.locator("#installed")).to_be_visible()
        expect(window.locator("#install")).to_be_hidden()
        window.close()
        assert page.evaluate("!!navigator.serviceWorker.controller")
        assert page.evaluate("caches.keys()") == []
        ctx.set_offline(True)
        try:
            fallback = page.goto(url)
            assert fallback.status == 503 and fallback.from_service_worker
            expect(page.locator("h1")).to_have_text("オフラインです")
        finally:
            ctx.set_offline(False)
        assert page.reload().ok
        expect(page.locator("h1")).to_have_text("スレッド一覧")
    finally:
        cdp.send("PWA.uninstall", app)
    page.reload()
    expect(page.locator("#install")).to_be_visible()
    expect(page.locator("#installed")).to_be_hidden()
    assert page.evaluate("navigator.getInstalledRelatedApps()") == []
    assert not errors, errors


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("url", help="HTTPS root URL of a PWA-enabled board")
    args = parser.parse_args()
    url = urlsplit(args.url)
    if (url.scheme != "https" or not url.hostname or url.username is not None or
            url.path not in ("", "/") or url.query or url.fragment):
        parser.error("Use the board's HTTPS root URL without credentials, query or fragment.")
    with tempfile.TemporaryDirectory() as home, sync_playwright() as pw:
        env = dict(os.environ, HOME=home, XDG_RUNTIME_DIR=home, DBUS_SESSION_BUS_ADDRESS="disabled:")
        for name in ("DATA_HOME", "CONFIG_HOME", "CACHE_HOME", "STATE_HOME"):
            env["XDG_" + name] = os.path.join(home, name.lower())
        with pw.chromium.launch_persistent_context(
            os.path.join(home, "profile"), channel="chromium", headless=False,
            env=env, locale="ja-JP", no_viewport=True,
        ) as context:
            check(context, f"https://{url.netloc}/")
    print("PASS インストール、再表示、単独起動、オフライン案内、復帰、アンインストール")


if __name__ == "__main__":
    main()
