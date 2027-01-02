"""Exercise actual Chromium WebMCP and the draft registration shape on disposable boards."""

import json
import os
from pathlib import Path
import runpy
import sys

from playwright.sync_api import sync_playwright

board = runpy.run_path(str(Path(__file__).with_name("browser.py")))["board"]
READ = {"board_status", "list_threads", "read_entry", "search_posts"}
PUBLIC = READ | {"create_thread", "reply"}


def rpc(client, base, method, **params):
    r = client.post(base + "/mcp", headers={"Accept": "application/json, text/event-stream",
                                          "MCP-Protocol-Version": "2025-11-25"},
                    data={"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
    assert r.status == 200 and "www-authenticate" not in r.headers and "mcp-session-id" not in r.headers
    return r.json()["result"]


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

    def execute(tool_name, **fields):
        value = page.evaluate("""async ([name, args]) => {
          const manager = document.modelContext;
          const tool = (await manager.getTools()).find(t => t.name === name);
          return manager.executeTool(tool, args);
        }""", [tool_name, fields])
        return json.loads(value) if isinstance(value, str) else value

    def check_catalog():
        tools = page.evaluate("""async () => (await document.modelContext.getTools()).map(t => ({
            name: t.name, description: t.description, schema: t.inputSchema, output: t.outputSchema,
            annotations: t.annotations, origin: t.origin
        }))""")
        assert len(tools) == 6 and {t["name"] for t in tools} == PUBLIC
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
        assert execute("board_status")["threads"] == 1
    assert not ctx.cookies() and not bad, bad
    ctx.close()
    print("PASS Chromium", browser.version, "native discovery, six tools on four screens, HTTP replay and errors")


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
        return {rows, status, other: await document.modelContext.getTools().then(tools => tools.length)};
    }""")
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
        browser.close()
