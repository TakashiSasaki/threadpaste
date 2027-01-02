"""Run the deployment examples with disposable state, loopback HTTP and Unix sockets."""

import argparse
from contextlib import ExitStack, contextmanager
from functools import partial
from http.client import HTTPConnection
import json
import os
from pathlib import Path
import shutil
import socket
import subprocess
import tempfile
import time


ROOT = Path(__file__).resolve().parents[1]


@contextmanager
def running(args, ready):
    with subprocess.Popen(args) as proc:
        try:
            for _ in range(200):
                if proc.poll() is not None:
                    raise RuntimeError(f"{args[0]} exited with {proc.returncode}")
                if ready():
                    break
                time.sleep(0.05)
            else:
                raise TimeoutError(args[0])
            yield
        finally:
            if proc.poll() is None:
                proc.terminate()
                try:
                    proc.wait(timeout=12)
                except subprocess.TimeoutExpired:
                    proc.kill()


def listening(port):
    with socket.socket() as s:
        return s.connect_ex(("127.0.0.1", port)) == 0


def request(where, host, path, expected, *, post=False, headers=None, data=None):
    conn = HTTPConnection("127.0.0.1", where if isinstance(where, int) else 80, timeout=5)
    try:
        if isinstance(where, Path):
            conn.sock = socket.socket(socket.AF_UNIX)
            conn.sock.settimeout(5)
            conn.sock.connect(str(where))
        conn.request("POST" if post else "GET", path, (data or "{}") if post else None,
                     {"Host": host, **(headers or {})})
        res = conn.getresponse()
        data = res.read()
        assert res.status == expected, (host, path, res.status, expected)
        return data
    finally:
        conn.close()


def check(binary, tmp, publish):
    # Local admin must never be the upstream of a public example.
    for name in ("Caddyfile.example", "Caddyfile.onion.example", "web.caddy", "mcp.caddy"):
        config = (ROOT / "deploy" / name).read_text()
        assert "18788" not in config and "threadpaste-admin" not in config
    grant = json.loads((ROOT / "deploy/admin.example.json").read_bytes())
    assert grant["admin_local"] == "all" and "admin_host" not in grant
    os.environ.update(HOME=str(tmp), XDG_CONFIG_HOME=str(tmp / "config"),
                      XDG_DATA_HOME=str(tmp / "data"), XDG_STATE_HOME=str(tmp / "state"))
    deploy = tmp / "deploy"
    deploy.mkdir()
    for filename in ("web.caddy", "mcp.caddy"):
        shutil.copyfile(ROOT / "deploy" / filename, deploy / filename)
    if publish:
        shutil.copyfile(ROOT / "deploy/landing.caddy", deploy / "landing.caddy")
        (tmp / "landing").mkdir()
        for name in ("index.html", "style.css", "site.js", "favicon.svg"):
            shutil.copyfile(ROOT / "landing" / name, tmp / "landing" / name)
    web = tmp / "web"
    web.mkdir()
    # Apply the documented Onion substitution only to the private config
    # and the Unix-socket Caddy site. This host never goes through DNS.
    mirror = "mirror.onion"
    sample = (ROOT / "deploy/web.example.json").read_text()
    (web / "boards.json").write_text(sample.replace("mirror.example", mirror))
    shutil.copyfile(ROOT / "landing/favicon.svg", web / "alpha.svg")
    for suffix, size in (("192", 192), ("512", 512), ("maskable", 412)):
        args = ["rsvg-convert", "-w", str(size), "-h", str(size)]
        if suffix == "maskable":
            args += ["--top", "50", "--left", "50", "--page-width", "512",
                     "--page-height", "512", "-b", "#004c3a"]
        subprocess.run([*args, "-o", f"alpha-{suffix}.png", "alpha.svg"], cwd=web, check=True)

    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        port = s.getsockname()[1]
    host = "mcp.example"
    board = "alpha.example"
    with ExitStack() as stack:
        sock = web / "service.sock"
        stack.enter_context(running([binary, "-boards", web / "boards.json", "-socket", sock], sock.exists))
        for name in ("Caddyfile.example", "Caddyfile.onion.example"):
            conf = (ROOT / "deploy" / name).read_text()
            if publish and name == "Caddyfile.example":
                marker = "# import /opt/threadpaste/deploy/landing.caddy "
                assert conf.count(marker) == 1
                conf = conf.replace(marker, marker[2:])
            conf = (conf.replace("/opt/threadpaste", str(tmp))
                    .replace("/run/threadpaste-web-bbs/web.sock", str(web / "service.sock"))
                    .replace("/run/threadpaste-onion/web.sock", str(tmp / "mirror.sock")))
            if name == "Caddyfile.example":
                # Keep the mirror on the second listener. Never request a certificate.
                conf = ("{\n admin off\n auto_https off\n persist_config off\n default_bind 127.0.0.1\n}\n"
                        + conf.replace(f"{board}, mirror.example {{", f"http://{board}:{port} {{")
                        .replace(f"{host} {{", f"http://{host}:{port} {{"))
                ready = partial(listening, port)
            else:
                conf = conf.replace("mirror.example", mirror)
                ready = (tmp / "mirror.sock").exists
            config = tmp / name
            config.write_text(conf)
            options = ["--config", config, "--adapter", "caddyfile"]
            subprocess.run(["caddy", "validate", *options], check=True)
            stack.enter_context(running(["caddy", "run", *options], ready))

        onion = tmp / "mirror.sock"
        assert onion.stat().st_mode & 0o777 == 0o660
        for where, domain in ((port, board), (onion, mirror)):
            home = request(where, domain, "/", 200)
            assert "一行掲示板".encode() in home
            assert "板一覧".encode() in home and home.count(b'class="board-name"') == 1
            request(where, domain, "/mcp", 405)
            assert "WebMCP".encode() in request(where, domain, "/mcp/guide/", 200)
            request(where, domain, "/webmcp.js", 200)
        request(onion, board, "/", 404)
        request(onion, host, "/mcp", 404, post=True)
        for path in ("/manifest.webmanifest", "/sw.js", "/icon-maskable.png"):
            request(port, board, path, 200)
            request(onion, mirror, path, 404)
        data = json.dumps({"jsonrpc": "2.0", "id": 1, "method": "tools/list", "params": {}})
        headers = {"Content-Type": "application/json", "Accept": "application/json, text/event-stream"}
        for where, domain in ((port, board), (onion, mirror), (port, host)):
            tools = json.loads(request(where, domain, "/mcp", 200, post=True, data=data,
                                       headers=headers))["result"]["tools"]
            assert {tool["name"] for tool in tools} == {
                "list_boards", "board_status", "list_threads", "read_entry", "search_posts", "create_thread", "reply"}
            directory = json.dumps({"jsonrpc": "2.0", "id": 2, "method": "tools/call",
                                    "params": {"name": "list_boards", "arguments": {}}})
            result = json.loads(request(where, domain, "/mcp", 200, post=True, data=directory,
                                        headers=headers))["result"]["structuredContent"]["boards"]
            assert len(result) == 1 and result[0]["name"] == "一行掲示板" and result[0]["current"]
            base = "http://mirror.onion/" if domain == mirror else "https://alpha.example/"
            assert result[0]["url"] == base and result[0]["mcp_url"] == base + "mcp"
            assert "board_id" not in result[0]
            request(where, domain, "/mcp", 403, post=True, data=data,
                    headers={**headers, "Origin": "https://unrelated.example"})
            for path in ("/bbs/alpha/mcp", "/oauth/mcp", "/ip/mcp", "/mcp/",
                         "/.well-known/oauth-protected-resource/mcp"):
                request(where, domain, path, 404, post=True)
        request(port, host, "/p/1", 302)
        request(port, host, "/p/1", 404, post=True)
        request(port, host, "/unknown", 404)
        for path in ("/admin/boards.json", "/boards.json", "/allowed.caddy", "/.git/config"):
            request(port, host, path, 404)
        for filename in ("index.html", "style.css", "site.js", "favicon.svg"):
            path = "/" if filename == "index.html" else "/" + filename
            raw = request(port, host, path, 200 if publish else 404)
            if publish:
                assert raw == (ROOT / "landing" / filename).read_bytes()
        # Incoming IP headers cannot reset the shared quota across aliases.
        limited = 0
        for i in range(90):
            conn = HTTPConnection("127.0.0.1", port, timeout=5)
            try:
                conn.request("POST", "/mcp", data, {
                    **headers, "Host": board if i % 2 else host,
                    "X-Real-IP": f"192.0.2.{i+1}", "X-Forwarded-For": f"192.0.2.{i+1}"})
                r = conn.getresponse()
                r.read()
                assert r.status in (200, 429), r.status
                if r.status == 429:
                    assert r.getheader("Retry-After") == "1"
                    limited += 1
                    break
            finally:
                conn.close()
        assert limited, "Caddy allowed client-controlled rate keys"
        print("PASS web-only proxies, PWA, public MCP, no admin routes, guide", publish)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    args = parser.parse_args()
    os.umask(0o077)
    for publish in (False, True):
        with tempfile.TemporaryDirectory(dir="/tmp", prefix="tp-") as directory:
            check(args.binary.resolve(strict=True), Path(directory), publish)
