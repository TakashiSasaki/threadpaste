"""Exercise actual Chromium WebMCP and the draft registration shape on disposable boards."""

from functools import partial
from http.client import HTTPConnection
import json
import os
from pathlib import Path
import runpy
import socket
import sys
import tempfile
from urllib.parse import urlsplit

from playwright.sync_api import sync_playwright

board = runpy.run_path(str(Path(__file__).with_name("browser.py")))["board"]
READ = {"list_boards", "board_status", "list_threads", "read_entry", "search_posts"}
PUBLIC = READ | {"create_thread", "reply"}


def rpc(client, base, method, **params):
    r = client.post(base + "/mcp", headers={"Accept": "application/json, text/event-stream",
                                          "MCP-Protocol-Version": "2025-11-25"},
                    data={"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
    assert r.status == 200 and "www-authenticate" not in r.headers and "mcp-session-id" not in r.headers
    return r.json()["result"]


def execute_tool(page, tool_name, **fields):
    value = page.evaluate("""async ([name, args]) => {
      const manager = document.modelContext;
      const tool = (await manager.getTools()).find(t => t.name === name);
      return manager.executeTool(tool, args);
    }""", [tool_name, fields])
    return json.loads(value) if isinstance(value, str) else value


def native(browser, base):
    ctx = browser.new_context(locale="ja-JP")
    page = ctx.new_page()
    bad = []
    page.on("pageerror", lambda err: bad.append(str(err)))
    page.on("console", lambda msg: bad.append(msg.text) if msg.type == "error" else None)
    page.on("request", lambda req: bad.append(req.url) if not req.url.startswith(base + "/") else None)
    page.goto(base)
    assert page.evaluate("typeof document.modelContext?.getTools") == "function"
    assert page.locator('footer a[href="/mcp/guide/"]').count() == 1

    execute = partial(execute_tool, page)

    def check_catalog():
        tools = page.evaluate("""async () => (await document.modelContext.getTools()).map(t => ({
            name: t.name, description: t.description, schema: t.inputSchema, output: t.outputSchema,
            annotations: t.annotations, origin: t.origin
        }))""")
        assert len(tools) == len(PUBLIC) and {t["name"] for t in tools} == PUBLIC
        for t in tools:
            name = t["name"]
            assert t["origin"] == base and t["description"] == definitions[name]["description"]
            assert t["schema"] == definitions[name]["inputSchema"]
            assert t["output"]["anyOf"][0] == definitions[name]["outputSchema"]
            assert t["annotations"]["readOnlyHint"] == (name in READ)
            assert t["annotations"]["consequentialHint"] == (name not in READ)
            assert t["annotations"]["untrustedContentHint"]

    definitions = {t["name"]: t for t in rpc(ctx.request, base, "tools/list")["tools"]}
    assert set(definitions) == PUBLIC
    check_catalog()
    assert page.locator(".board-list .board-name").all_text_contents() == ["Threadpaste"]
    assert page.locator(".board-list [aria-current]").get_attribute("href") == "/"
    directory = execute("list_boards")
    assert directory == {"boards": [{"name": "Threadpaste", "current": True, "url": "/", "mcp_url": "/mcp"}]}
    assert directory == rpc(ctx.request, base, "tools/call", name="list_boards", arguments={})["structuredContent"]
    assert execute("board_status")["threads"] == 0
    assert execute("list_threads")["threads"] == []
    post = {"title": "読書会", "body": "新刊の感想", "format": "markdown",
            "request_id": "webmcp-first-0001", "image_url": "https://images.example/photo.png"}
    first = execute("create_thread", **post)
    assert first["permalink"] == "/p/1#r1"
    assert rpc(ctx.request, base, "tools/call", name="create_thread", arguments=post)["structuredContent"] == first
    assert execute("create_thread", **dict(post, title="変更"))["isError"]
    assert execute("reply", thread_id=1, request_id="webmcp-reply-0001", body="不可", name="管理人")["isError"]
    reply = execute("reply", thread_id=1, request_id="webmcp-reply-0002", body="感想です", name="読者", sage=True)
    assert reply["number"] == 2
    assert execute("search_posts", query="感想")["total"] == 2
    assert execute("list_threads")["threads"][0]["replies"] == 1
    args = {"thread_id": 1, "number": 2}
    entry = execute("read_entry", **args)
    assert entry["name"] == "読者" and not entry["by_admin"] and entry["sage"]
    assert entry == rpc(ctx.request, base, "tools/call", name="read_entry", arguments=args)["structuredContent"]
    for path in ("/new", "/search", "/p/1", "/"):
        page.goto(base + path)
        check_catalog()
        assert execute("list_boards") == directory
        assert execute("board_status")["threads"] == 1
    assert not ctx.cookies() and not bad, bad
    ctx.close()
    print("PASS Chromium", browser.version, "native discovery, seven tools on four screens, HTTP replay and errors")


def route_to_board(page, sock, hosts):
    # Serve real responses from disposable state without requesting DNS or TLS.
    def forward(route):
        req = route.request
        url = urlsplit(req.url)
        assert url.hostname in hosts, req.url
        conn = HTTPConnection(url.hostname, timeout=5)
        try:
            conn.sock = socket.socket(socket.AF_UNIX)
            conn.sock.settimeout(5)
            conn.sock.connect(sock)
            headers = {k: v for k, v in req.headers.items()
                       if k in ("accept", "content-type", "origin", "mcp-protocol-version")}
            path = url.path + ("?" + url.query if url.query else "")
            conn.request(req.method, path, req.post_data_buffer, {"Host": url.hostname, **headers})
            res = conn.getresponse()
            route.fulfill(status=res.status, headers=dict(res.getheaders()), body=res.read())
        finally:
            conn.close()
    page.route("**/*", forward)


def multi_board(browser, binary):
    config = {"public_board_list": True, "boards": [
        {"id": "alpha", "name": "総合", "subtitle": "今日の話題",
         "web_hosts": ["alpha.example", "mirror.example", "alpha.onion", "mirror.onion"]},
        {"id": "books", "name": "読書会", "web_hosts": ["books.example"],
         "list_on": {"mirror.example": "books.example", "books.example": "books.example"}},
        {"id": "music", "name": "音楽", "web_hosts": ["music.onion"],
         "list_on": {"mirror.onion": "music.onion", "music.onion": "music.onion"}},
        {"id": "tech", "name": "技術板", "web_hosts": ["tech.example", "tech.onion"],
         "list_on": {"mirror.example": "tech.example", "mirror.onion": "tech.onion"}},
    ]}
    hosts = {host for t in config["boards"] for host in t["web_hosts"]}
    serve = runpy.run_path(str(Path(__file__).with_name("mcp_operator.py")))["serve"]
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        with (root / "boards.json").open("x") as f:
            os.fchmod(f.fileno(), 0o600)
            json.dump(config, f)
        with serve(binary.resolve(), root) as sock:
            browse_directory(browser, sock, hosts)
        # Isolate the two high-volume browser checks from each other's rate limits.
        with serve(binary.resolve(), root) as sock:
            reply_names(browser, sock, hosts)


def browse_directory(browser, sock, hosts):
    for enabled, origin, second, other in (
        (True, "https://mirror.example", "読書会", "https://books.example/"),
        (False, "http://mirror.onion", "音楽", "http://music.onion/"),
    ):
        ctx = browser.new_context(java_script_enabled=enabled, locale="ja-JP", service_workers="block")
        page = ctx.new_page()
        route_to_board(page, sock, hosts)
        # A different alias for this very board has only its own listing.
        single = origin.replace("mirror.", "alpha.")
        page.goto(single)
        assert page.locator(".board-name").all_text_contents() == ["総合"]
        if enabled:
            rows = execute_tool(page, "list_boards")["boards"]
            assert len(rows) == 1 and rows[0]["url"] == single + "/" and rows[0]["current"]
        page.goto(origin)
        names = ["総合", second, "技術板"]
        assert page.locator(".board-name").all_text_contents() == names
        assert page.locator(".board-list [aria-current]").get_attribute("href") == "/"
        links = page.locator(".board-list a")
        assert links.nth(1).get_attribute("href") == other
        for width in (320, 390, 768, 1024):
            page.set_viewport_size({"width": width, "height": 800})
            assert page.evaluate("document.documentElement.scrollWidth <= innerWidth")
            assert links.evaluate_all("links => links.every(a => a.scrollWidth <= a.clientWidth)")
        if enabled:
            rows = execute_tool(page, "list_boards")["boards"]
            assert [b["name"] for b in rows] == names
            assert [b["current"] for b in rows] == [True, False, False]
            assert [b["url"] for b in rows] == [origin + "/", other, "https://tech.example/"]
            assert all(b["mcp_url"] == b["url"] + "mcp" and "board_id" not in b for b in rows)
        links.nth(1).click()
        assert page.url == other
        assert page.locator(".board-name").all_text_contents() == [second]
        assert page.locator(".board-list [aria-current] .board-name").inner_text() == second
        if enabled:
            assert [b["name"] for b in execute_tool(page, "list_boards")["boards"]] == [second]
        ctx.close()
    print("PASS distinct single and multiple lists per Web and Onion host, navigation, narrow layouts and WebMCP")


def reply_names(browser, sock, hosts):
    # All four aliases serve the very same database and thread numbers.
    ctx = browser.new_context(service_workers="block", locale="ja-JP")
    page = ctx.new_page()
    page.set_default_timeout(5000)
    errors = []
    page.on("pageerror", lambda error: errors.append(str(error)))
    route_to_board(page, sock, hosts)
    home = "https://alpha.example"
    page.goto(home)
    for i in (1, 2):
        post = execute_tool(page, "create_thread", request_id=f"local-name-{i}", body=f"話題 {i}")
        assert post["thread_id"] == i
    name = page.locator('#write input[name="name"]')
    for origin, value in (("https://alpha.example", "甲"), ("https://mirror.example", "乙"),
                          ("http://alpha.onion", "丙"), ("http://mirror.onion", "丁")):
        page.goto(origin + "/p/1")
        assert name.input_value() == ""
        name.fill(value)
        page.locator("#write textarea").fill("下書き")
        page.locator("#write input[name=image_url]").fill("https://images.example/secret.png")
        page.locator("#write [name=sage]").check()
        assert page.evaluate("Object.values(localStorage)") == [value]
        if origin != home:
            continue
        page.goto(origin + "/p/2")
        assert name.input_value() == ""
        name.fill("別スレ")
        page.goto(origin + "/p/1?page=1&to=1#write")
        assert name.input_value() == value
        assert page.locator("textarea").input_value() == ">>1\n"
        assert not page.locator("#write [name=sage]").is_checked()
        assert not page.locator("#write input[name=image_url]").input_value()
    for origin, value in (("http://alpha.onion", "丙"), ("http://mirror.onion", "丁"), (home, "甲")):
        page.goto(origin + "/p/1")
        assert name.input_value() == value
    # A tool call does not inherit the browser's saved name.
    post = execute_tool(page, "reply", request_id="local-anon-1", thread_id=1, body="匿名で返信")
    assert post["number"] == 2
    page.reload()
    assert page.locator("#r2 .name").inner_text() == "名無しさん"
    assert name.input_value() == "甲"
    name.fill("")
    page.reload()
    assert name.input_value() == ""
    page.goto(home + "/p/2")
    assert name.input_value() == "別スレ"
    page.goto("https://mirror.example/p/1")
    assert name.input_value() == "乙"
    assert not errors and not ctx.cookies()
    ctx.close()

    print("PASS name isolation across 2 threads and 4 origins, reset and anonymous WebMCP")


def draft(browser, base):
    ctx = browser.new_context()
    ctx.add_init_script("""window.registered = new Map();
        window.toolManager = {
          registerTool(tool) { window.registered.set(tool.name, tool); return Promise.resolve(); },
          waitForToolsUntil(ready) { window.ready = ready; }
        };""")
    page = ctx.new_page()
    page.goto(base)
    result = page.evaluate("""async () => {
        await window.ready;
        const rows = Array.from(window.registered.values(), t => ({name: t.name, ...t.naturalLanguageProperties}));
        const status = await window.registered.get("board_status").execute({}, {signal: new AbortController().signal});
        const list = await window.registered.get("list_boards").execute({});
        return {rows, status, list, other: await document.modelContext.getTools().then(tools => tools.length)};
    }""")
    assert result["list"]["boards"][0]["current"]
    assert result["other"] == 0 and result["status"]["threads"] == 1
    assert {r["name"] for r in result["rows"]} == PUBLIC
    for row in result["rows"]:
        assert row["description"] and row["inputSchema"]["type"] == "object" and row["outputSchema"]["anyOf"]
        assert row["annotations"] == {"audienceHint": "user", "outputTrustHint": "untrusted",
                                      "effectHint": "none" if row["name"] in READ else "consequential"}
    ctx.close()
    print("PASS WebMCP draft registration fixture, schemas, read and no double registration")


if __name__ == "__main__":
    with board(Path(sys.argv[1])) as base, sync_playwright() as p:
        browser = p.chromium.launch(executable_path=os.environ.get("CHROMIUM"),
                                    args=["--enable-features=WebMCPTesting",
                                          "--enable-blink-features=WebMCP,WebMCPTesting"])
        native(browser, base)
        draft(browser, base)
        multi_board(browser, Path(sys.argv[1]))
        browser.close()
