"""Compare stdio and HTTP against the same two disposable boards."""

import asyncio
from contextlib import contextmanager
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile

import mcp
from mcp import ClientSession
from mcp.client.stdio import StdioServerParameters, stdio_client
from mcp.client.streamable_http import streamable_http_client

# v2 switched transports and renamed the exception. Both clients still
# use the same MCP wire fields, exposed as Pydantic serialization aliases.
if hasattr(mcp, "MCPError"):
    import httpx2 as httpx
    from mcp import MCPError
else:
    import httpx
    from mcp import McpError as MCPError


def wire(model):
    return model.model_dump(by_alias=True)


@contextmanager
def serve(binary, root, profile=None):
    sock = root / "web.sock"
    options = ["-admin-listen", "127.0.0.1:0"] if profile else ["-socket", sock]
    args = [binary, "-boards", profile or root / "boards.json", *options]
    env = dict(os.environ, XDG_STATE_HOME=str(root))
    with subprocess.Popen(args, env=env, stderr=subprocess.PIPE, text=True) as proc:
        try:
            started = proc.stderr.readline()
            assert "listening on " in started, started
            if profile:
                assert "local admin MCP listening on 127.0.0.1:" in started, started
                yield "http://" + started.split()[-1] + "/mcp"
            else:
                assert sock.stat().st_mode & 0o777 == 0o660
                yield str(sock)
        finally:
            if proc.poll() is None:
                proc.terminate()
                proc.wait(12)
            assert proc.returncode == 0, proc.returncode
            assert profile or not sock.exists()


async def exercise(url, board, first):
    async with httpx.AsyncClient(trust_env=False) as http:
        async with streamable_http_client(url, http_client=http) as (rx, tx, *_):
            async with ClientSession(rx, tx) as session:
                info = await session.initialize()
                assert wire(info)["serverInfo"]["name"] == "threadpaste-" + board
                tools = (await session.list_tools()).tools
                assert len(tools) == 8

                async def call(tool, **fields):
                    result = wire(await session.call_tool(tool, fields))
                    assert not result["isError"], (tool, result["content"])
                    return result["structuredContent"]

                status = await call("board_status")
                assert status["board_id"] == board
                if first:
                    assert status["threads"] == 0
                    await call("set_board", notice=board + " の案内", paused=True)
                    for _ in range(2):
                        post = await call("post_as_admin", request_id="board-0001", body=board + " の記録")
                        assert post["permalink"] == "/p/1#r1"
                        await call("set_thread", thread_id=1, pinned=True, locked=True)
                        reply = await call("reply_as_admin", thread_id=1, request_id="comment-0002",
                                           body=">>1\n" + board + " の返信", sage=True)
                        assert reply["number"] == 2
                    await call("set_board", paused=False)
                status = await call("board_status")
                assert status["settings"] == {"notice": board + " の案内", "paused": False}
                assert status["threads"] == status["replies"] == 1
                listing = (await call("list_threads"))["threads"]
                assert len(listing) == 1 and listing[0]["pinned"] and listing[0]["locked"]
                entry = await call("read_entry", thread_id=1, number=2)
                assert entry["sage"] and entry["by_admin"] and board in entry["body"]
                assert (await call("search_posts", query=board))["total"] == 2
                other = "beta" if board == "alpha" else "alpha"
                assert (await call("search_posts", query=other))["total"] == 0
                for key in ("Origin", "X-Forwarded-For", "X-Threadpaste-Peer", "Via"):
                    denied = await http.post(url, headers={key: "127.0.0.1"}, json={})
                    assert denied.status_code == 403
                denied = await http.post(url, headers={"Host": "not-local.example"}, json={})
                assert denied.status_code == 403
                return tools


async def all_boards(url):
    async with httpx.AsyncClient(trust_env=False) as http:
        async with streamable_http_client(url, http_client=http) as (rx, tx, *_):
            async with ClientSession(rx, tx) as session:
                assert wire(await session.initialize())["serverInfo"]["name"] == "threadpaste-admin"
                tools = (await session.list_tools()).tools
                assert len(tools) == 10
                for tool in tools:
                    required = wire(tool)["inputSchema"].get("required", [])
                    assert ("board_id" in required) == (tool.name not in ("list_boards", "search_all_boards"))

                async def call(tool, **fields):
                    result = wire(await session.call_tool(tool, fields))
                    assert not result["isError"], (tool, result["content"])
                    return result["structuredContent"]

                try:
                    rejected = await session.call_tool("set_board", {"paused": True})
                except MCPError as e:
                    assert e.error.code == -32602
                else:
                    assert wire(rejected)["isError"]

                boards = (await call("list_boards"))["boards"]
                assert [b["board_id"] for b in boards] == ["alpha", "beta"]
                hits = await call("search_all_boards", query="返信", scope="comments")
                assert hits["total"] == 2
                assert {r["board_id"] for r in hits["results"]} == {"alpha", "beta"}
                for hit in hits["results"]:
                    board = hit["board_id"]
                    entry = await call("read_entry", board_id=board, thread_id=hit["thread_id"], number=hit["number"])
                    assert entry["body"] == ">>1\n" + board + " の返信"
                    status = await call("board_status", board_id=board)
                    assert not status["settings"]["paused"]
                    assert (await call("search_posts", board_id=board, query="返信"))["total"] == 1
                    assert len((await call("list_threads", board_id=board))["threads"]) == 1
                    await call("set_board", board_id=board, notice=board + " の案内")
                    await call("set_thread", board_id=board, thread_id=1, pinned=True)
                    # Repeating a scoped request through /mcp must not publish a second copy.
                    post = await call("post_as_admin", board_id=board, request_id="board-0001", body=board + " の記録")
                    assert post["permalink"] == "/p/1#r1"
                    reply = await call("reply_as_admin", board_id=board, thread_id=1, request_id="comment-0002",
                                       body=">>1\n" + board + " の返信", sage=True)
                    assert reply["permalink"] == "/p/1#r2"
                for b in (await call("list_boards"))["boards"]:
                    assert b["threads"] == b["replies"] == 1
                return tools


def catalog(tools):
    result = {}
    for entry in tools:
        item = wire(entry)
        assert not item.get("_meta") and entry.name not in result
        result[entry.name] = item
    return result


async def compare_stdio(binary, root, config, http_tools, scoped):
    params = StdioServerParameters(command=binary, args=["-mcp-stdio", "-boards", str(config)],
                                   env={"XDG_STATE_HOME": str(root)})
    async with stdio_client(params) as (rx, tx):
        async with ClientSession(rx, tx) as session:
            info = wire(await session.initialize())["serverInfo"]
            assert info["name"] == ("threadpaste-alpha" if scoped else "threadpaste-admin")
            tools = (await session.list_tools()).tools
            assert catalog(tools) == catalog(http_tools)
            dest = {} if scoped else {"board_id": "alpha"}

            async def call(name, **args):
                result = wire(await session.call_tool(name, args))
                assert not result["isError"], name
                return result["structuredContent"]

            if not scoped:
                assert [b["board_id"] for b in (await call("list_boards"))["boards"]] == ["alpha", "beta"]
            # A scoped caller cannot switch boards. The all-board caller
            # cannot access a board outside its configuration.
            try:
                bad = await session.call_tool("board_status", {"board_id": "beta" if scoped else "missing"})
            except MCPError as err:
                assert err.error.code == -32602
            else:
                assert wire(bad)["isError"]
            # Replay an HTTP publication over stdio. It must not add a copy.
            post = await call("post_as_admin", **dest, request_id="board-0001", body="alpha の記録")
            assert post["permalink"] == "/p/1#r1"
            row = await call("board_status", **dest)
            assert row["board_id"] == "alpha" and row["threads"] == row["replies"] == 1
            assert (await call("search_posts", **dest, query="beta"))["total"] == 0
            # Commit a real settings change on this disposable DB. The other
            # stdio process must observe it and restore it for the web check.
            before, after = "alpha の案内", "一時的なお知らせ"
            if scoped:
                before, after = after, before
            assert row["settings"]["notice"] == before
            await call("set_board", **dest, notice=after)
            assert (await call("board_status", **dest))["settings"]["notice"] == after


async def public(http, host):
    async with streamable_http_client("http://" + host + "/mcp", http_client=http) as (rx, tx, *_):
        async with ClientSession(rx, tx) as session:
            assert wire(await session.initialize())["serverInfo"]["name"] == "threadpaste"
            names = set(catalog((await session.list_tools()).tools))
            assert names == {"list_boards", "board_status", "list_threads", "read_entry", "search_posts", "create_thread", "reply"}
            board = host.split(".")[0]
            async def call(tool, **fields):
                result = wire(await session.call_tool(tool, fields))
                assert not result["isError"], (tool, result["content"])
                return result["structuredContent"]

            listing = await call("list_boards")
            assert list(listing) == ["boards"]
            # Links are one-way. Only alpha.example lists both boards.
            expected = [("alpha", "alpha.example"), ("beta", "beta.example")] if host == "alpha.example" else [(board, host)]
            assert listing["boards"] == [
                {"name": name, "current": board == name, "url": f"https://{target}/",
                 "mcp_url": f"https://{target}/mcp"} for name, target in expected
            ]
            before = await call("board_status")
            assert "board_id" not in before and before["name"] == board
            assert (await call("read_entry", thread_id=1, number=2))["by_admin"]
            denied = await session.call_tool("reply", {"thread_id": 1, "request_id": "locked-0001", "body": "不可"})
            assert wire(denied)["isError"] and "停止" in wire(denied)["content"][0]["text"]
            post = await call("create_thread", request_id="board-0001", body=board + " の一般投稿")
            assert post["thread_id"] == 2
            reply = await call("reply", thread_id=2, request_id="comment-0002", body="一般の感想", name="読者")
            assert reply["number"] == 2
            assert (await call("search_posts", query="感想"))["total"] == 1
            assert not (await call("read_entry", thread_id=2, number=2))["by_admin"]
            assert len((await call("list_threads"))["threads"]) == 2


async def main(binary):
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        boards = ["alpha", "beta"]
        config = {"public_board_list": True, "boards": [
            {"id": "alpha", "name": "alpha", "web_hosts": ["alpha.example", "alpha.mirror.example"]},
            {"id": "beta", "name": "beta", "web_hosts": ["beta.example", "beta.mirror.example"],
             "list_on": {"alpha.example": "beta.example", "beta.example": "beta.example",
                         "beta.mirror.example": "beta.mirror.example"}},
        ]}
        with (root / "boards.json").open("x") as f:
            os.fchmod(f.fileno(), 0o600)
            json.dump(config, f)
        env = dict(os.environ, XDG_STATE_HOME=str(root))
        configs = ["-boards", root / "boards.json"]
        operator = ["-admin-listen", "127.0.0.1:0"]
        profiles = {}
        for mode, ids in (("all", boards), ("alpha", ["alpha"]), ("beta", ["beta"])):
            path = root / (mode + ".json")
            with path.open("x") as f:
                os.fchmod(f.fileno(), 0o600)
                json.dump({"admin_local": "all" if mode == "all" else "board",
                           "boards": [{"id": k, "name": k} for k in ids]}, f)
            profiles[mode] = path
        local = ["-boards", profiles["all"]]
        stdio = ["-mcp-stdio", *local]
        for invalid in [operator, stdio, configs + operator, local + operator + ["-listen", "127.0.0.1:0"],
                        local + operator + ["-socket", root / "web.sock"], local + ["-mcp-socket", root / "old.sock"],
                        configs + ["-db", root / "other.db"], ["-mcp-stdio"], configs + ["-mcp-stdio"],
                        stdio + operator, stdio + ["-listen", "127.0.0.1:0"], stdio + ["-socket", root / "web.sock"],
                        stdio + ["-db", root / "other.db"], stdio + ["-version"], ["-boards", profiles["alpha"]]]:
            p = subprocess.run([binary, *invalid], env=env, timeout=5, capture_output=True, input=b"")
            assert p.returncode != 0 and b"listening on " not in p.stderr and not p.stdout
        assert not (root / "threadpaste").exists()
        for first in [True, False]:
            with (serve(binary, root) as web, serve(binary, root, profiles["all"]) as op,
                  serve(binary, root, profiles["alpha"]) as alpha, serve(binary, root, profiles["beta"]) as beta):
                for addr in ["", "0.0.0.0:0", "[::]:0", ":0", "localhost:0", "192.0.2.1:0"]:
                    p = subprocess.run([binary, *local, "-admin-listen", addr], env=env, timeout=5,
                                       capture_output=True, input=b"")
                    assert p.returncode != 0 and b"listening on " not in p.stderr and not p.stdout
                scoped = await asyncio.gather(exercise(alpha, "alpha", first), exercise(beta, "beta", first))
                shared = await all_boards(op)
                await compare_stdio(binary, root, profiles["all"], shared, False)
                await compare_stdio(binary, root, profiles["alpha"], scoped[0], True)
                async with httpx.AsyncClient(transport=httpx.AsyncHTTPTransport(uds=web), trust_env=False) as http:
                    for board in config["boards"]:
                        for host in board["web_hosts"]:
                            res = await http.get("http://" + host + "/p/1")
                            assert board["name"] + " の案内" in res.text and "★ 管理人" in res.text
                            assert 'id="write"' not in res.text
                            assert all(k not in res.text for k in boards if k != board["name"])
                            if not first:
                                await public(http, host)
                    assert (await http.get("http://unknown.example/")).status_code == 404
                    assert (await http.post("http://alpha.example/bbs/alpha/mcp")).status_code == 404
        p = subprocess.run([binary, *stdio], env=env, timeout=5, capture_output=True, input=b"")
        assert p.returncode == 0 and not p.stdout and not p.stderr
        # A complete JSON-RPC request verifies the byte limit independently of malformed JSON.
        oversized = json.dumps({"jsonrpc": "2.0", "id": 1, "method": "ping",
                                "params": {"_meta": {"test": "private-marker" + "x" * (256 << 10)}}})
        for bad in (b"private-marker\n", oversized.encode() + b"\n"):
            p = subprocess.run([binary, *stdio], env=env, timeout=5, capture_output=True, input=bad)
            assert p.returncode != 0 and not p.stdout and b"private-marker" not in p.stderr
    print("PASS seven public tools, ten/all and eight/board local admin tools, stdio and loopback, isolation, replay, restart, EOF and bad frames.")


if __name__ == "__main__":
    asyncio.run(main(str(Path(sys.argv[1]).resolve())))
