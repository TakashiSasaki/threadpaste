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


def request(where, host, path, expected, *, post=False, headers=None):
    conn = HTTPConnection("127.0.0.1", where if isinstance(where, int) else 80, timeout=5)
    try:
        if isinstance(where, Path):
            conn.sock = socket.socket(socket.AF_UNIX)
            conn.sock.settimeout(5)
            conn.sock.connect(str(where))
        conn.request("POST" if post else "GET", path, "{}" if post else None,
                     {"Host": host, **(headers or {})})
        res = conn.getresponse()
        data = res.read()
        assert res.status == expected, (host, path, res.status, expected)
        return data
    finally:
        conn.close()


def check(binary, tmp, publish):
    # Keep both copyable examples OAuth-only, including direct loopback clients.
    docs = (ROOT / "deploy/README.md").read_text()
    manual = json.loads(docs.split("```json\n", 1)[1].split("\n```", 1)[0])
    for config in (manual, json.loads((ROOT / "deploy/admin.example.json").read_bytes())):
        assert config["admin_all"]["oauth"]["issuer"]
        assert config["admin_all"].get("allow_loopback", False) is False
    os.environ.update(HOME=str(tmp), XDG_CONFIG_HOME=str(tmp / "config"),
                      XDG_DATA_HOME=str(tmp / "data"), XDG_STATE_HOME=str(tmp / "state"))
    deploy = tmp / "deploy"
    deploy.mkdir()
    for filename in ("web.caddy", "admin-all.caddy"):
        shutil.copyfile(ROOT / "deploy" / filename, deploy / filename)
    if publish:
        shutil.copyfile(ROOT / "deploy/landing.caddy", deploy / "landing.caddy")
        (tmp / "landing").mkdir()
        for name in ("index.html", "style.css", "site.js", "favicon.svg"):
            shutil.copyfile(ROOT / "landing" / name, tmp / "landing" / name)
    (tmp / "allowed.caddy").write_text("remote_ip 127.0.0.1 ::1\n")
    for role in ("web", "admin"):
        folder = tmp / role
        folder.mkdir()
        shutil.copyfile(ROOT / "deploy" / f"{role}.example.json", folder / "boards.json")
    web = tmp / "web"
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
    host = "admin.example"
    board = "alpha.example"
    mirror = "mirror.example"
    with ExitStack() as stack:
        for role, option in (("web", "-socket"), ("admin", "-mcp-socket")):
            sock = tmp / role / "service.sock"
            stack.enter_context(running([binary, "-boards", sock.parent / "boards.json",
                                         option, sock], sock.exists))
        for name in ("Caddyfile.example", "Caddyfile.onion.example"):
            conf = (ROOT / "deploy" / name).read_text()
            if publish and name == "Caddyfile.example":
                marker = "# import /opt/threadpaste/deploy/landing.caddy "
                assert conf.count(marker) == 1
                conf = conf.replace(marker, marker[2:])
            conf = (conf.replace("/opt/threadpaste", str(tmp))
                    .replace("/etc/threadpaste/allowed.caddy", str(tmp / "allowed.caddy"))
                    .replace("/run/threadpaste-web-bbs/web.sock", str(web / "service.sock"))
                    .replace("/run/user/1000/threadpaste-admin/mcp.sock", str(tmp / "admin/service.sock"))
                    .replace("/run/threadpaste-onion/web.sock", str(tmp / "mirror.sock")))
            if name == "Caddyfile.example":
                # Keep the mirror on the second listener. Never request a certificate.
                conf = ("{\n admin off\n auto_https off\n persist_config off\n default_bind 127.0.0.1\n}\n"
                        + conf.replace(f"{board}, {mirror} {{", f"http://{board}:{port} {{")
                        .replace(f"{host} {{", f"http://{host}:{port} {{"))
                ready = partial(listening, port)
            else:
                ready = (tmp / "mirror.sock").exists
            config = tmp / name
            config.write_text(conf)
            options = ["--config", config, "--adapter", "caddyfile"]
            subprocess.run(["caddy", "validate", *options], check=True)
            stack.enter_context(running(["caddy", "run", *options], ready))

        onion = tmp / "mirror.sock"
        assert onion.stat().st_mode & 0o777 == 0o660
        for where, domain in ((port, board), (onion, mirror)):
            assert "一行掲示板".encode() in request(where, domain, "/", 200)
            request(where, domain, "/mcp", 404)
        request(onion, board, "/", 404)
        request(onion, host, "/mcp", 404, post=True)
        for path in ("/manifest.webmanifest", "/sw.js", "/icon-maskable.png"):
            request(port, board, path, 200)
            request(onion, mirror, path, 404)
        meta = request(port, host, "/.well-known/oauth-protected-resource/mcp", 200)
        assert json.loads(meta)["resource"] == "https://admin.example/mcp"
        request(port, host, "/mcp", 401, post=True)
        request(port, host, "/mcp", 403, post=True, headers={"Origin": "https://alpha.example"})
        request(port, host, "/mcp/", 404, post=True)
        request(port, host, "/unknown", 404)
        for path in ("/admin/boards.json", "/boards.json", "/allowed.caddy", "/.git/config"):
            request(port, host, path, 404)
        for filename in ("index.html", "style.css", "site.js", "favicon.svg"):
            path = "/" if filename == "index.html" else "/" + filename
            raw = request(port, host, path, 200 if publish else 404)
            if publish:
                assert raw == (ROOT / "landing" / filename).read_bytes()
        print("PASS split settings, both proxies, PWA, protected MCP and 404s, guide", publish)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    args = parser.parse_args()
    os.umask(0o077)
    for publish in (False, True):
        with tempfile.TemporaryDirectory(dir="/tmp", prefix="tp-") as directory:
            check(args.binary.resolve(strict=True), Path(directory), publish)
