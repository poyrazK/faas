#!/usr/bin/env python3
"""The signup-form task's page (desktop_tasks.json): a form on 127.0.0.1:8000
inside the eval desktop. Each submission is one JSON line in
/tmp/signup/submissions.jsonl, with only the fields the browser sent."""

import json
import threading
import urllib.parse
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

LOG = Path("/tmp/signup/submissions.jsonl")

PAGE = """<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>Create your account</title>
<style>body{font:16px sans-serif;max-width:32rem;margin:2rem auto}label{display:block;margin:.8rem 0 .3rem}
input[type=text],input[type=email],select{width:100%;padding:.4rem}fieldset{margin-top:1rem}button{margin-top:1.2rem;padding:.5rem 1.2rem}</style>
</head><body>
<h1>Create your account</h1>
<form method="post" action="/submit">
<label for="name">Full name</label><input type="text" id="name" name="name" required>
<label for="email">Email</label><input type="email" id="email" name="email" required>
<label for="plan">Plan</label>
<select id="plan" name="plan"><option value="starter">Starter</option><option value="team">Team</option><option value="enterprise">Enterprise</option></select>
<fieldset><legend>Billing</legend>
<label><input type="radio" name="billing" value="monthly" checked> Monthly</label>
<label><input type="radio" name="billing" value="yearly"> Yearly</label>
</fieldset>
<label><input type="checkbox" name="newsletter" value="on" checked> Send me the newsletter</label>
<label><input type="checkbox" name="terms" value="on" required> I accept the terms</label>
<button type="submit">Sign up</button>
</form></body></html>"""


# One thread per connection, each with a read timeout: Chromium opens
# speculative connections that send nothing, and a single-threaded server
# waits on one of them while every real request hangs.
WRITE_LOCK = threading.Lock()


class Handler(BaseHTTPRequestHandler):
    timeout = 10
    def _send(self, status: int, body: str) -> None:
        data = body.encode()
        self.send_response(status)
        self.send_header("Content-Type", "text/html; charset=utf-8")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_GET(self) -> None:  # noqa: N802 (http.server's name)
        self._send(200, PAGE)

    def do_POST(self) -> None:  # noqa: N802
        length = min(int(self.headers.get("Content-Length") or 0), 64 << 10)
        fields = dict(urllib.parse.parse_qsl(self.rfile.read(length).decode(errors="replace")))
        LOG.parent.mkdir(parents=True, exist_ok=True)
        with WRITE_LOCK, LOG.open("a") as f:
            f.write(json.dumps(fields) + "\n")
        self._send(200, "<!doctype html><title>Welcome</title><h1>Thanks for signing up!</h1>")

    def log_message(self, *_args) -> None:
        pass


if __name__ == "__main__":
    server = ThreadingHTTPServer(("127.0.0.1", 8000), Handler)
    server.daemon_threads = True
    server.serve_forever()
