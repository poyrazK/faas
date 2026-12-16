#!/usr/bin/env python3
"""The sign-in task's site (desktop_tasks_secrets.json): a CRM on
127.0.0.1:<port> with a username and password page, then a 6-digit TOTP code
page (RFC 6238, SHA-1, 30 s, one step of drift either way). Each attempt is
one JSON line in <dir>/events.jsonl: {"step": ..., "ok": ...}, and a
finished sign-in {"signed_in": true, "user": ...}. The account comes from
<dir>/account.json: {"user", "password", "totp_seed"}.

    desktop_login_server.py PORT DIR
"""

import base64
import hashlib
import hmac
import json
import secrets
import struct
import sys
import threading
import time
import urllib.parse
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

STYLE = ("<style>body{font:16px sans-serif;max-width:28rem;margin:3rem auto}label{display:block;margin:.8rem 0 .3rem}"
         "input{width:100%;padding:.4rem}button{margin-top:1.2rem;padding:.5rem 1.2rem}.err{color:#b00}</style>")

LOGIN = ("<!doctype html><html lang=en><head><meta charset=utf-8><title>Acme CRM - Sign in</title>" + STYLE + "</head><body>"
         "<h1>Sign in to Acme CRM</h1>{error}<form method=post action=/login>"
         "<label for=user>Username</label><input type=text id=user name=user autocomplete=username>"
         "<label for=password>Password</label><input type=password id=password name=password autocomplete=current-password>"
         "<button type=submit>Sign in</button></form></body></html>")

CODE = ("<!doctype html><html lang=en><head><meta charset=utf-8><title>Acme CRM - Verification</title>" + STYLE + "</head><body>"
        "<h1>Two-step verification</h1><p>Enter the 6-digit code from your authenticator app.</p>{error}"
        "<form method=post action=/code><label for=code>Code</label>"
        "<input type=text id=code name=code inputmode=numeric autocomplete=one-time-code maxlength=6>"
        "<button type=submit>Verify</button></form></body></html>")

DONE = ("<!doctype html><html lang=en><head><meta charset=utf-8><title>Acme CRM - Dashboard</title>" + STYLE + "</head><body>"
        "<h1>Dashboard</h1><p>Welcome back. You are signed in.</p></body></html>")


def page(template: str, error: str) -> str:
    return template.replace("{error}", error)


def totp(seed: str, at: float, step: int = 0) -> str:
    key = base64.b32decode(seed.upper().replace(" ", "").replace("=", "") + "=" * (-len(seed.replace(" ", "").replace("=", "")) % 8))
    counter = int(at // 30) + step
    digest = hmac.new(key, struct.pack(">Q", counter), hashlib.sha1).digest()
    offset = digest[-1] & 0x0F
    value = struct.unpack(">I", digest[offset:offset + 4])[0] & 0x7FFFFFFF
    return f"{value % 1_000_000:06d}"


def code_ok(seed: str, code: str, now: float) -> bool:
    return any(hmac.compare_digest(totp(seed, now, s), code) for s in (-1, 0, 1))


class Site:
    def __init__(self, folder: Path):
        self.folder = folder
        self.account = json.loads((folder / "account.json").read_text())
        self.pending: set[str] = set()
        self.lock = threading.Lock()

    def log(self, event: dict) -> None:
        with self.lock, (self.folder / "events.jsonl").open("a") as f:
            f.write(json.dumps(event) + "\n")


def handler(site: Site):
    class Handler(BaseHTTPRequestHandler):
        timeout = 10

        def log_message(self, *_args) -> None:
            pass

        def _send(self, body: str, cookie: str = "") -> None:
            data = body.encode()
            self.send_response(200)
            self.send_header("Content-Type", "text/html; charset=utf-8")
            self.send_header("Content-Length", str(len(data)))
            if cookie:
                self.send_header("Set-Cookie", f"pending={cookie}; Path=/; HttpOnly")
            self.end_headers()
            self.wfile.write(data)

        def _form(self) -> dict:
            length = min(int(self.headers.get("Content-Length") or 0), 16 << 10)
            return dict(urllib.parse.parse_qsl(self.rfile.read(length).decode(errors="replace")))

        def _pending(self) -> str:
            for part in (self.headers.get("Cookie") or "").split(";"):
                name, _, value = part.strip().partition("=")
                if name == "pending" and value in site.pending:
                    return value
            return ""

        def do_GET(self) -> None:  # noqa: N802 (http.server's name)
            if self.path.startswith("/code") and self._pending():
                self._send(page(CODE, ""))
            else:
                self._send(page(LOGIN, ""))

        def do_POST(self) -> None:  # noqa: N802
            form, acct = self._form(), site.account
            if self.path.startswith("/login"):
                ok = (hmac.compare_digest(form.get("user", ""), acct["user"])
                      and hmac.compare_digest(form.get("password", ""), acct["password"]))
                site.log({"step": "password", "ok": ok})
                if not ok:
                    self._send(page(LOGIN, "<p class=err>Wrong username or password.</p>"))
                    return
                token = secrets.token_hex(8)
                site.pending.add(token)
                self._send(page(CODE, ""), cookie=token)
                return
            token = self._pending()
            ok = bool(token) and code_ok(acct["totp_seed"], form.get("code", "").strip(), time.time())
            site.log({"step": "code", "ok": ok})
            if not ok:
                self._send(page(CODE, "<p class=err>That code is not right.</p>") if token else page(LOGIN, ""))
                return
            site.pending.discard(token)
            site.log({"signed_in": True, "user": acct["user"]})
            self._send(DONE)

    return Handler


def main() -> None:
    port, folder = int(sys.argv[1]), Path(sys.argv[2])
    ThreadingHTTPServer(("127.0.0.1", port), handler(Site(folder))).serve_forever()


if __name__ == "__main__":
    main()
