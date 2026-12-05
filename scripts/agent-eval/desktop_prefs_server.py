#!/usr/bin/env python3
"""The notification-prefs task's page (desktop_tasks.json): 60 small
checkboxes in a short scrolled list on 127.0.0.1:8001, five of them on at
first. Each save is one JSON line in /tmp/prefs/submissions.jsonl with the
names of the boxes that were on."""

import html
import json
import threading
import urllib.parse
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

LOG = Path("/tmp/prefs/submissions.jsonl")

TOPICS = [
    "Account created", "Password changed", "New sign-in", "Two-factor enabled", "API key created", "API key revoked",
    "Member invited", "Member joined", "Member removed", "Role changed", "Project created", "Project archived",
    "Deploy started", "Deploy succeeded", "Deploy failed", "Rollback started", "Rollback finished", "Build cache cleared",
    "Domain added", "Domain verified", "Certificate renewed", "Certificate expiring", "DNS check failed", "Uptime check failed",
    "Uptime recovered", "Latency above target", "Error rate spike", "Crash loop", "Memory limit reached", "Disk nearly full",
    "Backup finished", "Backup failed", "Restore finished", "Database paused", "Database resumed", "Replica lagging",
    "Queue backlog", "Cron missed", "Cron failed", "Webhook failing", "Webhook disabled", "Integration connected",
    "Integration error", "Invoice issued", "Invoice paid", "Payment failed", "Card expiring", "Plan changed",
    "Usage at 80%", "Usage at 100%", "Spend cap reached", "Credit added", "Weekly usage digest", "Monthly report",
    "Product news", "Feature previews", "Security advisories", "Maintenance windows", "Status incidents", "Survey invitations",
]
DEFAULT_ON = {"Product news", "Feature previews", "Survey invitations", "Monthly report", "Deploy succeeded"}


def slug(topic: str) -> str:
    return "".join(c if c.isalnum() else "-" for c in topic.lower()).strip("-").replace("--", "-")


def page() -> str:
    rows = "\n".join(
        f'<label><input type="checkbox" name="{slug(t)}"{" checked" if t in DEFAULT_ON else ""}> {html.escape(t)}</label>'
        for t in TOPICS)
    return f"""<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>Notification settings</title>
<style>body{{font:12px sans-serif;max-width:26rem;margin:1.5rem auto}}
#list{{height:260px;overflow-y:scroll;border:1px solid #999;padding:.3rem}}
#list label{{display:block;margin:.1rem 0}}input[type=checkbox]{{width:11px;height:11px}}button{{margin-top:.8rem}}</style>
</head><body>
<h1>Email notifications</h1>
<p>Choose which events send you an email.</p>
<form method="post" action="/save">
<div id="list">
{rows}
</div>
<button type="submit">Save preferences</button>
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
        self._send(200, page())

    def do_POST(self) -> None:  # noqa: N802
        length = min(int(self.headers.get("Content-Length") or 0), 64 << 10)
        fields = dict(urllib.parse.parse_qsl(self.rfile.read(length).decode(errors="replace")))
        LOG.parent.mkdir(parents=True, exist_ok=True)
        with WRITE_LOCK, LOG.open("a") as f:
            f.write(json.dumps(fields) + "\n")
        self._send(200, "<!doctype html><title>Saved</title><h1>Preferences saved</h1>")

    def log_message(self, *_args) -> None:
        pass


if __name__ == "__main__":
    server = ThreadingHTTPServer(("127.0.0.1", 8001), Handler)
    server.daemon_threads = True
    server.serve_forever()
