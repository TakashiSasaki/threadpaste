"""Test two boards with the Python MCP client and disposable Unix sockets."""

import asyncio
from contextlib import contextmanager
import json
import os
from pathlib import Path
import secrets
import subprocess
import sys
import tempfile

import mcp
from mcp import ClientSession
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
def serve(binary, root, mode):
    sock = root / (mode + ".sock")
    args = [binary, "-boards", root / "boards.json", "-" + mode, sock]
    env = dict(os.environ, XDG_STATE_HOME=str(root))
    with subprocess.Popen(args, env=env, stderr=subprocess.PIPE, text=True) as proc:
        try:
            started = proc.stderr.readline()
            assert "listening on " in started, started
            assert sock.stat().st_mode & 0o777 == (0o600 if mode == "mcp-socket" else 0o660)
            yield str(sock)
        finally:
            if proc.poll() is None:
                proc.terminate()
                proc.wait(12)
            assert proc.returncode == 0, proc.returncode
            assert not sock.exists()


async def exercise(sock, board, token, first):
    url = "http://admin.example/bbs/" + board + "/mcp"
    async with httpx.AsyncClient(transport=httpx.AsyncHTTPTransport(uds=sock), trust_env=False,
                                 headers={"Authorization": "Bearer " + token}) as http:
        async with streamable_http_client(url, http_client=http) as (rx, tx, *_):
            async with ClientSession(rx, tx) as session:
                info = await session.initialize()
                assert wire(info)["serverInfo"]["name"] == "threadpaste-" + board
                assert len((await session.list_tools()).tools) == 8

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
                denied = await http.post("http://admin.example/bbs/" + other + "/mcp", json={})
                assert denied.status_code == 401


async def all_boards(sock):
    url = "http://admin.example/mcp"
    async with httpx.AsyncClient(transport=httpx.AsyncHTTPTransport(uds=sock), trust_env=False,
                                 headers={"X-Threadpaste-Peer": "127.0.0.1"}) as http:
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


async def main(binary):
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        tokens = {key: secrets.token_hex(32) for key in ["alpha", "beta"]}
        config = {"admin_host": "admin.example", "admin_all": {"allow_loopback": True}, "boards": []}
        for key, token in tokens.items():
            config["boards"].append({"id": key, "name": key, "admin": True,
                                     "web_hosts": [key + ".example", key + ".mirror.example"]})
            with (root / (key + ".token")).open("x") as f:
                os.fchmod(f.fileno(), 0o600)
                f.write(token)
        with (root / "boards.json").open("x") as f:
            os.fchmod(f.fileno(), 0o600)
            json.dump(config, f)
        env = dict(os.environ, XDG_STATE_HOME=str(root))
        configs = ["-boards", root / "boards.json"]
        operator = ["-mcp-socket", root / "admin.sock"]
        for invalid in [operator, configs + operator + ["-listen", "127.0.0.1:0"],
                        configs + operator + ["-socket", root / "web.sock"],
                        configs + ["-db", root / "other.db"]]:
            p = subprocess.run([binary, *invalid], env=env, timeout=5, capture_output=True)
            assert p.returncode != 0 and b"listening on " not in p.stderr
        assert not (root / "threadpaste").exists()
        for first in [True, False]:
            with serve(binary, root, "mcp-socket") as op, serve(binary, root, "socket") as web:
                await asyncio.gather(*(exercise(op, key, tok, first) for key, tok in tokens.items()))
                await all_boards(op)
                async with httpx.AsyncClient(transport=httpx.AsyncHTTPTransport(uds=web), trust_env=False) as http:
                    for board in config["boards"]:
                        for host in board["web_hosts"]:
                            res = await http.get("http://" + host + "/p/1")
                            assert board["name"] + " の案内" in res.text and "★ 管理人" in res.text
                            assert 'id="write"' not in res.text
                            assert all(k not in res.text for k in tokens if k != board["name"])
                    assert (await http.get("http://unknown.example/")).status_code == 404
                    assert (await http.post("http://alpha.example/bbs/alpha/mcp")).status_code == 404
    print("Two boards, four hostnames, ten shared and eight scoped tools, separate tokens, web isolation and restart OK.")


if __name__ == "__main__":
    asyncio.run(main(str(Path(sys.argv[1]).resolve())))
