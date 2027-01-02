# adr: 20261027090013 §12 — E2B-style Python code runs on Gregale by changing
# the import and the API key: Sandbox.create/connect/list/kill, commands in
# the foreground (streamed when handlers are given) and background, files in
# and outside /workspace, ports and their preview tokens; unsupported calls
# fail with an error naming the call and the alternative.

from __future__ import annotations

import base64
import http.client
import io
import json
import socket
import time
import unittest
from datetime import datetime, timedelta, timezone
from typing import Any, Dict, List, Optional
from unittest import mock
from urllib.parse import parse_qs, urlsplit

from gregale_sandbox_e2b import (
    CommandExitException,
    FilesystemEvent,
    FilesystemEventType,
    InvalidArgumentException,
    NotFoundException,
    PtySize,
    Sandbox,
    SandboxException,
    SandboxMetrics,
    VolumeAttach,
    SandboxNotFoundException,
    SandboxQuery,
    SandboxState,
    SyncSelected,
    UnsupportedException,
    VolumeVersionBehindException,
    WatchHandle,
    WriteEntry,
)
from gregale_sandbox_e2b import commands as commands_module
from gregale_sandbox_e2b import filesystem as filesystem_module

API = "https://api.gregale.test"
ID = "0b0e6a1c-2f6a-4c8e-9d43-6f3f1d2a9b10"
MISSING = "11111111-0000-0000-0000-000000000000"
FORK = "f0f0f0f0-0000-4000-8000-000000000001"


class FakeResponse:
    def __init__(self, status: int, body: bytes = b"", content_type: str = "application/json") -> None:
        self.status = status
        self.headers = {"Content-Type": content_type}
        self._body = io.BytesIO(body)

    def read(self, amt: Optional[int] = None) -> bytes:
        return self._body.read() if amt is None else self._body.read(amt)

    def __iter__(self):
        return iter(self._body.readlines())

    def close(self) -> None:
        pass


def js(status: int, body: Any) -> FakeResponse:
    return FakeResponse(status, json.dumps(body).encode())


class FakeGregale:
    def __init__(self) -> None:
        self.state = "queued"
        self.kind = "ephemeral"
        self.links: List[Dict[str, Any]] = []
        self.controls: List[str] = []
        # ADR-20261209094558 amendment 1: resume bodies and agentd's refusal.
        self.resume_bodies: List[Dict[str, Any]] = []
        self.pause_bodies: List[Dict[str, Any]] = []
        self.refuse_resume = False
        self.outcome: Optional[Dict[str, str]] = None
        self.fork_req: Optional[Dict[str, Any]] = None
        self.fork_state = "ready"
        self.forks_deleted = 0
        self.checkpoint_req: Optional[Dict[str, Any]] = None
        self.checkpoint_polls = 0
        self.created: Optional[Dict[str, Any]] = None
        self.patched: Optional[Dict[str, Any]] = None
        self.deleted = 0
        self.execs: List[Dict[str, Any]] = []
        self.files: Dict[str, bytes] = {}
        self.ports: List[Dict[str, Any]] = []
        self.tcp_answer: Optional[str] = None
        self.keep_tcp = False  # an apid of the previous release answers the address even to tcp=False
        self.ignore_allowlist = False
        self.background: Dict[str, Dict[str, Any]] = {}
        self.inputs: List[Dict[str, Any]] = []
        self.session_env: Optional[Dict[str, str]] = None
        self.code: List[Dict[str, Any]] = []
        # Stream the first result as an "output" event, as a current gateway does.
        self.stream_outputs = False
        # The session is from before the files API reached outside /workspace.
        self.inside_only = False
        self.run_as: List[Optional[str]] = []
        self.reads: List[Dict[str, str]] = []
        # Whether a command read may wait for output: yes, no or busy.
        self.waits = "yes"
        self.watches: List[Dict[str, str]] = []
        self.browser_running = False
        self.actions: List[Dict[str, Any]] = []
        self.action_results: Dict[int, Dict[str, Any]] = {}
        self.action_polls: List[str] = []

    def view(self) -> Dict[str, Any]:
        v: Dict[str, Any] = {
            "id": ID,
            "state": self.state,
            "kind": self.kind,
            "preset": "codex",
            "ram_mb": 2048,
            "network": {"mode": "registries"},
            "idle_timeout_s": 300,
            "expires_at": "2026-11-05T04:00:00.123456789Z",
            "created_at": "2026-11-05T00:00:00Z",
            "labels": {"team": "evals"},
        }
        if getattr(self, "mcp", None):
            v["mcp"] = self.mcp
        if self.outcome:
            v["outcome"] = self.outcome
        if self.state in ("queued", "ready", "frozen"):
            v["token"] = "sbx-1"
            v["token_expires_at"] = (datetime.now(timezone.utc) + timedelta(minutes=15)).isoformat().replace("+00:00", "Z")
        return v

    def __call__(self, method: str, url: str, headers: Dict[str, str], body: Optional[bytes], timeout: Optional[float]) -> FakeResponse:
        parts = urlsplit(url)
        assert url.startswith(API)
        query = {k: v[0] for k, v in parse_qs(parts.query).items()}
        path = parts.path
        auth = headers.get("Authorization")
        base = f"/v1/sandboxes/{ID}"
        text = (body or b"").decode() if headers.get("Content-Type") == "application/json" else ""
        if auth == "Bearer key-1":
            if method == "POST" and path == "/v1/sandboxes":
                self.created = json.loads(text)
                if self.created.get("kind"):
                    self.kind = self.created["kind"]
                return js(201, self.view())
            if method == "POST" and path == f"{base}/checkpoints":
                self.checkpoint_req = json.loads(text)
                return js(202, {"id": "kp-1", "name": "warm", "state": "saving"})
            if method == "GET" and path == "/v1/sandbox-checkpoints/warm":
                self.checkpoint_polls += 1
                return js(200, {"id": "kp-1", "name": "warm", "state": "ready" if self.checkpoint_polls >= 2 else "saving"})
            if method == "GET" and path == f"/v1/sandboxes/{FORK}":
                self.state = "ready" if self.state == "queued" else self.state
                return js(200, {**self.view(), "id": FORK, "state": self.fork_state, "kind": "ephemeral", "forked_from": ID, "token": "sbx-1"})
            if method == "DELETE" and path == f"/v1/sandboxes/{FORK}":
                self.forks_deleted += 1
                return js(200, {**self.view(), "state": "closed"})
            if method == "POST" and path in (f"{base}/pause", f"{base}/resume", f"{base}/fork"):
                op = path[len(base):]
                self.controls.append(op)
                if op == "/fork":
                    self.fork_req = json.loads(text)
                    return js(201, {"forks": [{**self.view(), "id": FORK, "state": "queued", "kind": "ephemeral"}]})
                self.state = "pausing" if op == "/pause" else "resuming"
                if op == "/pause":
                    self.pause_bodies.append(json.loads(text) if text else {})
                if op == "/resume":
                    req = json.loads(text) if text else {}
                    self.resume_bodies.append(req)
                    self.outcome = None
                    if self.refuse_resume and not req.get("accept_older_volume_versions"):
                        self.state = "paused"
                        self.outcome = {"code": "sandbox_volume_version_behind", "message": "accept the older version"}
                return js(202, self.view())
            if path == f"{base}/browser/request-rules":
                if method == "PUT":
                    self.request_rules = json.loads(text)
                return js(200, {**getattr(self, "request_rules", {}), "revision": 2, "applied_revision": 2, "hits": [{"id": "img", "hits": 3}]})
            if method == "POST" and path == f"{base}/actions":
                self.actions.append(json.loads(text))
                return js(202, {"sandbox_id": ID, "seq": len(self.actions), "state": "pending"})
            if method == "GET" and path.startswith(f"{base}/actions/") and path.endswith("/pdf"):
                return FakeResponse(200, b"%PDF-1.7", "application/pdf")
            if method == "GET" and path.startswith(f"{base}/actions/") and path.endswith("/screenshot"):
                return FakeResponse(200, b"jpeg", "image/jpeg")
            if method == "GET" and path.startswith(f"{base}/actions/"):
                seq = int(path.rsplit("/", 1)[1])
                self.action_polls.append(query.get("wait", ""))
                if len(self.action_polls) == 1:
                    return js(200, {"sandbox_id": ID, "seq": seq, "state": "running"})
                return js(200, {"sandbox_id": ID, "seq": seq, "state": "done", **self.action_results[seq]})
            if method == "GET" and path == "/v1/sandboxes":
                return js(200, {"items": [self.view()], "next_before": ""})
            if path == f"/v1/sandboxes/{MISSING}":
                return js(404, {"code": "sandbox_not_found", "status": 404})
            if method == "GET" and path == base:
                if self.state in ("queued", "resuming"):
                    self.state = "ready"
                elif self.state == "pausing":
                    self.state = "paused"
                return js(200, self.view())
            if method == "PATCH" and path == base:
                self.patched = json.loads(text)
                return js(200, self.view())
            if method == "DELETE" and path == base:
                if self.state == "closed":
                    return js(404, {"code": "sandbox_not_found", "status": 404})
                self.deleted += 1
                self.state = "closed"
                return js(200, self.view())
            if method == "POST" and path == f"{base}/ports":
                req = json.loads(text)
                self.ports.append(req)
                view = {"port": req["port"], "url": f"https://{req['port']}-{ID}.preview.test"}
                if req["visibility"] == "private":
                    view["preview_token"] = "sbxp1.tok"
                tcp = (self.tcp_answer if self.tcp_answer is not None else f"tcp.test:{50000 + req['port']}") if req.get("tcp") is True or (req.get("tcp") is False and self.keep_tcp) else ""
                if tcp:
                    view["tcp_public_port"] = int(tcp.rsplit(":", 1)[1])
                    view["tcp_address"] = tcp
                if req.get("allowed_ips") and not self.ignore_allowlist:
                    view["allowed_ips"] = req["allowed_ips"]
                return js(201, view)
            if method == "GET" and path == f"{base}/ports":
                return js(200, {"items": [
                    {"port": 8080, "url": f"https://8080-{ID}.preview.test"},
                    {"port": 5432, "url": f"https://5432-{ID}.preview.test", "tcp_public_port": 55432, "tcp_address": "tcp.test:55432"},
                ]})
            if method == "POST" and path == f"{base}/file-links":
                req = json.loads(text)
                self.links.append(req)
                route = "files:upload" if req["op"] == "write" else "files:download"
                return js(201, {**req, "url": f"{base}/{route}?gregale_file_token=sbxf1.tok", "expires_at": "2026-11-05T01:00:00Z"})
        if auth != "Bearer sbx-1" or not path.startswith(base):
            return FakeResponse(404, b"404 page not found", "text/plain")
        sub = path[len(base):]
        rel = query.get("path", "")
        if method == "POST" and sub == "/exec":
            req = json.loads(text)
            self.execs.append(req)
            script = req["cmd"][-1]
            if script == "gregale-browser" and req.get("background"):
                self.browser_running = True
            if req.get("background"):
                handle = f"c{len(self.background) + 1}"
                out = "$ " if req.get("tty") else "serving\n"
                self.background[handle] = {"out": out, "polls": 0, "finish_after": 2 if req.get("tty") else 100 if "server" in script else 1, "exit": 0}
                return js(202, {"handle": handle, "exit_code": 0, "wall_time_ms": 0})
            code = 1 if "false" in script else 0
            if script.startswith("gregale-browser --wait") and not self.browser_running:
                code = 1
            if "base64 < " in script:
                return js(200, {"stdout": base64.b64encode(b"outside").decode() + "\n", "stderr": "", "exit_code": 0, "wall_time_s": 0})
            if headers.get("Accept") == "text/event-stream":
                frames = 'event: stdout\ndata: "line 1\\n"\n\nevent: stderr\ndata: "warn\\n"\n\n' + f'event: result\ndata: {{"exit_code":{code},"stdout":"","stderr":"","wall_time_s":0.1}}\n\n'
                return FakeResponse(200, frames.encode(), "text/event-stream")
            return js(200, {"stdout": f"out:{script}", "stderr": "boom" if code else "", "exit_code": code, "wall_time_s": 0.1})
        if method == "GET" and sub == "/exec":
            return js(200, {"commands": [{"handle": h, "argv": ["/bin/bash", "-l", "-c", "npm run server"], "running": c["polls"] < c["finish_after"] and not c.get("killed")} for h, c in self.background.items()]})
        if method == "POST" and sub.startswith("/exec/") and sub.endswith("/input"):
            handle = sub[len("/exec/"):-len("/input")]
            if handle not in self.background:
                return js(404, {"code": "sandbox_entry_not_found", "status": 404})
            self.inputs.append({"handle": handle, **json.loads(text)})
            return js(200, {"handle": handle, "argv": [], "running": True})
        if sub.startswith("/exec/"):
            handle = sub[len("/exec/"):]
            c = self.background.get(handle)
            if c is None:
                return js(404, {"code": "sandbox_entry_not_found", "status": 404})
            if method == "DELETE":
                c["killed"], c["exit"] = True, 137
                return js(200, {})
            c["polls"] += 1
            offset = int(query.get("stdout_offset", "0"))
            self.reads.append(query)
            if self.waits == "busy" and "wait_for" in query:
                return js(429, {"code": "sandbox_busy", "status": 429})
            waited = {"waited_for": query["wait_for"]} if self.waits == "yes" and "wait_for" in query else {}
            return js(200, {
                **waited,
                "handle": handle,
                "running": c["polls"] < c["finish_after"] and not c.get("killed"),
                "exit_code": c["exit"],
                "stdout": base64.b64encode(c["out"][offset:].encode()).decode(),
                "stderr": None,
                "stdout_offset": len(c["out"]),
                "stderr_offset": 0,
            })
        key = f"{method} {sub}"
        if sub.startswith("/files"):
            named = json.loads(text) if text else {}
            self.run_as.append(query.get("run_as") or named.get("run_as"))
            paths = [p for p in (rel, named.get("path"), named.get("from"), named.get("to")) if p]
            if self.inside_only and any(p.startswith("/") for p in paths):
                return js(422, {"code": "sandbox_unsupported", "status": 422, "detail": "files outside /workspace: this session was started before they worked. Start a new session, or use a command"})
            if sub == "/files:rename" and named["to"].startswith("/tmp/") != named["from"].startswith("/tmp/"):
                return js(422, {"code": "sandbox_unsupported", "status": 422, "detail": f"{named['from']} and {named['to']} are on different filesystems; move it with a command"})
        owned = {"owner": "root", "group": "app"} if rel.startswith("/") else {}
        if key == "POST /code":
            req = json.loads(text)
            self.code.append(req)
            run = {
                "results": [{"data": {"image/png": "iVBORw0KGgo=", "text/plain": "<Figure>"}}, {"data": {"text/plain": "42"}, "is_main_result": True}],
                "logs": {"stdout": ["hi\n"], "stderr": []},
                "execution_count": 2,
            }
            if "1/0" in req["code"]:
                run["error"] = {"name": "ZeroDivisionError", "value": "division by zero", "traceback": "Traceback"}
            if headers.get("Accept") == "text/event-stream":
                final = dict(run, logs={"stdout": [], "stderr": []})
                outputs = f'event: output\ndata: {json.dumps(run["results"][0])}\n\nevent: stdout\ndata: "late\\n"\n\n' if self.stream_outputs else ""
                frames = 'event: stdout\ndata: "hi\\n"\n\n' + outputs + f"event: result\ndata: {json.dumps(final)}\n\n"
                return FakeResponse(200, frames.encode(), "text/event-stream")
            return js(200, run)
        if key == "POST /code/contexts":
            self.code.append({"create": json.loads(text)})
            return js(201, {"id": "abc123", "language": "python", "cwd": "/workspace"})
        if key == "GET /code/contexts":
            return js(200, {"contexts": [{"id": "default", "language": "python", "cwd": "/workspace"}]})
        if key in ("POST /code/contexts/abc123/restart", "DELETE /code/contexts/abc123"):
            self.code.append({method: sub})
            return js(200, {})
        if key == "PUT /env":
            self.session_env = json.loads(text)["env"]
            return js(200, {"names": sorted(self.session_env)})
        if key == "GET /files":
            return FakeResponse(200, self.files[rel], "application/octet-stream") if rel in self.files else js(404, {"code": "sandbox_entry_not_found", "status": 404})
        if key == "PUT /files":
            self.files[rel] = body or b""
            return js(200, {"bytes": len(body or b"")})
        if key == "GET /files:stat":
            if rel == "/root/.config":
                return js(403, {"code": "sandbox_permission_denied", "status": 403, "detail": "permission denied"})
            if rel == "/etc/passwd/x":
                return js(400, {"code": "sandbox_not_a_directory", "status": 400, "detail": "not a directory"})
            if rel not in self.files:
                return js(404, {"code": "sandbox_entry_not_found", "status": 404})
            return js(200, {"path": rel, "type": "file", "size": len(self.files[rel]), "mode": 0o644, "mtime_unix_ms": 0, **owned})
        if key == "GET /files:watch":
            self.watches.append(query)
            if rel == "gone":
                return js(404, {"code": "sandbox_entry_not_found", "status": 404, "detail": "gone does not exist"})
            frames = (
                "event: ready\ndata: {}\n\n: keepalive\n\n"
                'event: change\ndata: {"name":"a.txt","type":"create"}\n\n'
                'event: change\ndata: {"name":"sub","type":"remove","is_dir":true}\n\n'
                'event: end\ndata: {"reason":"timeout","events":2}\n\n'
            )
            return FakeResponse(200, frames.encode(), "text/event-stream")
        if key == "GET /files:list":
            return js(200, {"entries": [{"path": p, "type": "file", "size": 1, "mode": 0o644, "mtime_unix_ms": 0, **owned} for p in self.files if not rel.startswith("/") or p.startswith(rel + "/")]})
        if key == "POST /files:mkdir":
            if json.loads(text)["path"] in self.files:
                return js(400, {"code": "sandbox_not_a_directory", "status": 400, "detail": "not a directory"})
            return js(200, {})
        if key == "POST /files:rename":
            req = json.loads(text)
            self.files[req["to"]] = self.files.pop(req["from"])
            return js(200, {})
        if key == "POST /files:remove":
            self.files.pop(json.loads(text)["path"], None)
            return js(200, {})
        if key == "POST /workspace:persist":
            return js(200, {"snapshot_id": "snap-1"})
        if key == "GET /stats":
            if getattr(self, "stats_refusal", None):
                status, code = self.stats_refusal
                return js(status, {"code": code, "title": "x", "detail": "y"})
            return js(200, {
                "sandbox_id": ID, "state": "running", "vcpus": 2, "memory_limit_mb": 2048, "interval_seconds": 5,
                "history": [
                    {"at": "2026-12-14T16:00:00Z", "cpu_percent": 10, "memory_bytes": 100, "rx_bytes": 0, "tx_bytes": 0},
                    {"at": "2026-12-14T16:00:05Z", "cpu_percent": 50, "memory_bytes": 200, "rx_bytes": 7, "tx_bytes": 9},
                ],
                "disk": {"used_bytes": 1000, "total_bytes": 4000, "at": "2026-12-14T16:00:05Z"},
            })
        return js(404, {"code": "not_found"})


class ShimTest(unittest.TestCase):
    def setUp(self) -> None:
        self.fake = FakeGregale()
        self.opts = {"api_key": "key-1", "api_base": API, "transport": self.fake}
        commands_module.POLL_S = 0
        time_sleep = time.sleep
        self.addCleanup(setattr, time, "sleep", time_sleep)
        time.sleep = lambda s: None  # the fake starts queued; skip the backoff

    # adr: 20261214155209 §2
    def test_get_metrics_maps_live_stats(self) -> None:
        sbx = Sandbox.create("base", **self.opts)
        got = sbx.get_metrics()
        self.assertEqual(len(got), 2)
        self.assertEqual(got[1], SandboxMetrics(
            timestamp=datetime(2026, 12, 14, 16, 0, 5, tzinfo=timezone.utc), cpu_used_pct=50.0, cpu_count=2,
            mem_used=200, mem_total=2048 * 1024 * 1024, disk_used=1000, disk_total=4000))
        later = sbx.get_metrics(start=datetime(2026, 12, 14, 16, 0, 1, tzinfo=timezone.utc))
        self.assertEqual(len(later), 1)
        for refusal in ((409, "sandbox_not_ready"), (422, "sandbox_unsupported")):
            self.fake.stats_refusal = refusal
            self.assertEqual(sbx.get_metrics(), [], refusal)
        self.fake.stats_refusal = (503, "internal")
        with self.assertRaises(SandboxException):
            sbx.get_metrics()
        self.fake.stats_refusal = None
        self.fake.state = "paused"
        self.assertEqual(sbx.get_metrics(), [])

    # adr: 20261209094558 §1, §2
    def test_checkpoints_and_named_volumes(self) -> None:
        sbx = Sandbox.create("base", **self.opts)
        k = sbx.create_checkpoint("warm", metadata={"team": "a"}, poll=0)
        self.assertEqual(k.state, "ready")
        self.assertEqual(self.fake.checkpoint_req, {"name": "warm", "labels": {"team": "a"}})
        self.assertEqual(self.fake.checkpoint_polls, 2)
        Sandbox.create(
            checkpoint="warm",
            volumes=[VolumeAttach("data", "/data"), VolumeAttach("cache", "/cache", mode="ro", version="v1")],
            **self.opts,
        )
        self.assertEqual(
            self.fake.created,
            {
                "checkpoint": "warm",
                "volumes": [
                    {"volume": "data", "mount_path": "/data", "mode": "rw"},
                    {"volume": "cache", "mount_path": "/cache", "mode": "ro", "version": "v1"},
                ],
            },
        )

    def test_create_maps_e2b_options_and_waits_for_the_vm(self) -> None:
        sbx = Sandbox.create("base", timeout=120.5, metadata={"team": "evals"}, envs={"CI": "1"}, allow_internet_access=False, ports=[3000], **self.opts)
        self.assertEqual(sbx.sandbox_id, ID)
        self.assertEqual(self.fake.created, {"preset": "codex", "network": {"mode": "none"}, "idle_timeout_s": 121, "labels": {"team": "evals"}})
        self.assertEqual(sbx.get_host(3000), f"3000-{ID}.preview.test")
        self.assertEqual(sbx.preview_token(3000), "sbxp1.tok")
        with self.assertRaisesRegex(UnsupportedException, r"expose_port\(5173\)"):
            sbx.get_host(5173)
        # The envs are set in the session, so a command carries none of its own.
        self.assertEqual(self.fake.session_env, {"CI": "1"})
        sbx.commands.run("env")
        self.assertNotIn("env", self.fake.execs[-1])
        self.assertEqual(sbx.set_envs({"B": "2", "A": "1"}), ["A", "B"])
        custom = Sandbox("my-template", **self.opts)
        self.assertEqual(custom.sandbox_id, ID)
        self.assertEqual(self.fake.created, {"template": "my-template"})

    def test_create_names_an_egress_proxy_on_a_web_session(self) -> None:
        # adr: 20261202083459 §1 — an egress proxy implies network web.
        Sandbox.create("base", egress_proxy="office", **self.opts)
        self.assertEqual(self.fake.created, {"preset": "codex", "network": {"mode": "web", "egress_proxy": "office"}})
        with self.assertRaises(InvalidArgumentException):
            Sandbox.create("base", network="none", egress_proxy="office", **self.opts)

    def test_create_brokers_credentials_on_a_web_session(self) -> None:
        # adr: 20261208174206 §1, §6 — credentials go in the create request
        # and imply network web; a session without a network refuses them.
        creds = [{"env": "OPENAI_API_KEY", "hosts": ["api.openai.com"], "secret": {"group": "ai", "key": "OPENAI"}}]
        Sandbox.create("base", credentials=creds, **self.opts)
        self.assertEqual(self.fake.created, {"preset": "codex", "network": {"mode": "web"}, "credentials": creds})
        with self.assertRaises(InvalidArgumentException):
            Sandbox.create("base", network="none", credentials=creds, **self.opts)

    def test_create_caps_actions_and_names_an_org_profile(self) -> None:
        # adr: 20261203195815 §2, §4 — an organization's profile by slug and
        # the session's own action cap.
        Sandbox.create("base", network="web", browser=True, browser_profile="crm", browser_profile_org="acme",
                       browser_profile_mode="read_only", max_actions=40, **self.opts)
        self.assertEqual(self.fake.created, {"preset": "codex", "network": {"mode": "web"}, "browser": True,
                                             "browser_profile": {"name": "crm", "mode": "read_only", "org": "acme"},
                                             "max_actions": 40})
        with self.assertRaises(InvalidArgumentException):
            Sandbox.create("base", network="web", browser=True, browser_profile_org="acme", **self.opts)

    def test_create_names_mcp_servers_and_gives_their_address(self) -> None:
        # adr: 20261231093237
        servers = [{"name": "billing", "integration": ID, "path": "/mcp", "tools": ["lookup"]}]
        sbx = Sandbox.create("base", mcp={"servers": servers, "calls_per_day": 50}, **self.opts)
        self.assertEqual(self.fake.created, {"preset": "codex", "mcp": {"servers": servers, "calls_per_day": 50}})
        with self.assertRaises(UnsupportedException):
            sbx.get_mcp_url()
        self.fake.mcp = {"url": "http://127.0.0.1:2774/mcp", "servers": servers}
        self.assertEqual(sbx.get_mcp_url(), "http://127.0.0.1:2774/mcp")
        with self.assertRaises(UnsupportedException):  # E2B's catalogue
            Sandbox.create("base", mcp={"browserbase": {"apiKey": "x"}}, **self.opts)

    def test_create_asks_for_docker(self) -> None:
        # adr: 20261207161113 §1
        Sandbox.create("base", docker=True, **self.opts)
        self.assertEqual(self.fake.created, {"preset": "codex", "docker": True})

    def test_create_sets_device_viewport_and_user_agent(self) -> None:
        # adr: 20261205144118 §1, §4
        Sandbox.create("base", browser=True, device="iphone-15", user_agent="UA/{chrome}", **self.opts)
        self.assertEqual(self.fake.created, {"preset": "codex", "browser": True, "device": "iphone-15", "user_agent": "UA/{chrome}"})
        Sandbox.create("base", browser=True, viewport=(768, 1024, 2), mobile=True, **self.opts)
        self.assertEqual(self.fake.created["viewport"], {"width": 768, "height": 1024, "scale": 2.0, "mobile": True})
        with self.assertRaises(InvalidArgumentException):
            Sandbox.create("base", browser=True, viewport=(768,), **self.opts)
        with self.assertRaises(InvalidArgumentException):
            Sandbox.create("base", browser=True, viewport=(390.9, 844), **self.opts)
        with self.assertRaises(InvalidArgumentException):
            Sandbox.create("base", browser=True, mobile=True, **self.opts)

    def test_create_sets_locale_timezone_and_geolocation(self) -> None:
        # adr: 20261204171327 §1, §5
        Sandbox.create("base", network="web", browser=True, locale="de-DE", timezone="Europe/Berlin",
                       geolocation=(52.52, 13.405), **self.opts)
        self.assertEqual(self.fake.created, {"preset": "codex", "network": {"mode": "web"}, "browser": True,
                                             "locale": "de-DE", "timezone": "Europe/Berlin",
                                             "geolocation": {"latitude": 52.52, "longitude": 13.405}})
        Sandbox.create("base", browser=True, geolocation=(1, 2, 50), **self.opts)
        self.assertEqual(self.fake.created["geolocation"], {"latitude": 1.0, "longitude": 2.0, "accuracy": 50})
        with self.assertRaises(InvalidArgumentException):
            Sandbox.create("base", browser=True, geolocation=(1,), **self.opts)

    def test_browser_starts_chromium_and_answers_its_cdp_endpoint(self) -> None:
        # adr: 20261201180101 §1 — browser() starts Chromium once and hands
        # back a private CDP URL with its preview token.
        sbx = Sandbox.create("base", network="web", ram_mb=1024, browser=True, browser_profile="shop", record=True, **self.opts)
        self.assertEqual(self.fake.created, {"preset": "codex", "ram_mb": 1024, "network": {"mode": "web"}, "browser": True,
                                             "browser_profile": {"name": "shop"}, "record": True})
        b = sbx.browser(timeout=500)
        scripts = [(e["cmd"][-1], bool(e.get("background"))) for e in self.fake.execs]
        self.assertEqual(scripts, [("gregale-browser --wait 1", False), ("gregale-browser", True), ("gregale-browser --wait 120", False)])
        self.assertEqual(b.cdp_url, f"https://9222-{ID}.preview.test")
        self.assertEqual(b.headers, {"Authorization": "Bearer sbxp1.tok"})
        self.assertEqual(self.fake.ports[-1], {"port": 9222, "visibility": "private"})
        sbx.browser()
        self.assertEqual(len(self.fake.execs), 4, "a running browser is not started again")

    def test_browser_capture_reads(self) -> None:
        # adr: 20261206083500 §3, §5
        sbx = Sandbox.create("base", network="web", browser=True, capture_bodies=True, **self.opts)
        self.assertEqual(self.fake.created["capture_bodies"], True)
        with self.assertRaises(InvalidArgumentException):
            Sandbox.create("base", capture_bodies=True, **self.opts)
        # adr: 20261128180713 §4
        Sandbox.create("base", network="web", browser=True, allow_payment_frames=True, **self.opts)
        self.assertEqual(self.fake.created["allow_payment_frames"], True)
        with self.assertRaises(InvalidArgumentException):
            Sandbox.create("base", allow_payment_frames=True, **self.opts)
        sbx = Sandbox.create("base", network="web", browser=True, capture_bodies=True, **self.opts)
        page = {"entries": [{"seq": 4, "state": "done", "method": "GET", "url": "https://a.test/"}], "next_after": 4, "dropped": 0, "pending": 0}
        self.fake.action_results = {
            1: {"exit_code": 0, "result": page},
            2: {"exit_code": 0, "result": {"entries": [], "next_after": 0, "dropped": 0}},
            3: {"exit_code": 0, "result": {"entry": 4, "encoding": "text", "body": "{}"}},
            4: {"exit_code": 0, "result": {"path": "/workspace/x.har", "entries": 1, "bytes": 10}},
            5: {"exit_code": 1, "output": "request 9 is not in the capture"},
        }
        self.assertEqual(sbx.browser_network(errors_only=True, url_contains="a.test", after=2), page)
        self.assertEqual(self.fake.action_polls[:2], ["20", "20"], "a read is polled until it ends")
        self.assertEqual(sbx.browser_console(level="error")["next_after"], 0)
        self.assertEqual(sbx.browser_network_body(4)["body"], "{}")
        self.assertEqual(sbx.browser_har("/workspace/x.har")["entries"], 1)
        with self.assertRaises(SandboxException) as gone:
            sbx.browser_network_body(9)
        self.assertIn("not in the capture", str(gone.exception))
        self.assertEqual(self.fake.actions, [
            {"kind": "network", "after": 2, "url_contains": "a.test", "errors_only": True},
            {"kind": "console", "level": "error"},
            {"kind": "network_body", "entry": 4},
            {"kind": "har", "path": "/workspace/x.har"},
            {"kind": "network_body", "entry": 9},
        ])

    def test_browser_dialogs(self) -> None:
        # adr: 20261206152828 §2, §3
        sbx = Sandbox.create("base", network="web", browser=True, dialogs="leave", **self.opts)
        self.assertEqual(self.fake.created["dialogs"], "leave")
        for bad in ({"dialogs": "auto", "browser": True}, {"dialogs": "accept"}):
            with self.assertRaises(InvalidArgumentException):
                Sandbox.create("base", **bad, **self.opts)
        answered = {"type": "prompt", "message": "Name?", "answer": "accepted", "by": "action", "tab": 1}
        self.fake.action_results = {1: {"exit_code": 0, "result": {"url": "https://a.test/", "dialogs": [answered]}}}
        self.assertEqual(sbx.browser_answer_dialog(True, "Ada")["dialogs"], [answered])
        self.assertEqual(self.fake.actions, [{"kind": "snapshot", "dialog": {"accept": True, "text": "Ada"}}])
        with self.assertRaises(InvalidArgumentException):
            sbx.browser_answer_dialog(False, "x")

    def test_browser_request_rules(self) -> None:
        # adr: 20261214102716 §3, §6
        mock = {"id": "api", "url": "*://api.test/**", "action": "mock", "status": 201, "body": "[]"}
        sbx = Sandbox.create("base", network="web", browser=True, request_rules=[mock], block_resource_types=["image"], **self.opts)
        self.assertEqual(self.fake.created["request_rules"], [mock])
        self.assertEqual(self.fake.created["block_resource_types"], ["image"])
        with self.assertRaises(InvalidArgumentException):
            Sandbox.create("base", block_resource_types=["image"], **self.opts)
        out = sbx.set_browser_request_rules([{"id": "h", "url": "**", "action": "modify", "set_headers": {"X-T": "1"}}])
        self.assertEqual(self.fake.request_rules, {"request_rules": [{"id": "h", "url": "**", "action": "modify", "set_headers": {"X-T": "1"}}]})
        self.assertEqual(out["applied_revision"], 2)
        self.assertEqual(sbx.browser_request_rules()["hits"], [{"id": "img", "hits": 3}])
        sbx.set_browser_request_rules()
        self.assertEqual(self.fake.request_rules, {}, "no arguments clear the rules")

    def test_browser_storage_state(self) -> None:
        # adr: 20261206194509 §5
        state = {
            "cookies": [{"name": "sid", "value": "s3cret", "domain": "a.test", "path": "/", "expires": -1, "httpOnly": True, "secure": True, "sameSite": "Lax"}],
            "origins": [{"origin": "https://a.test", "localStorage": [{"name": "k", "value": "v"}]}],
        }
        self.fake.action_results = {1: {"exit_code": 0, "result": {"cookies": 1, "origins": 1, "skipped": 0}}}
        sbx = Sandbox.create("base", network="web", browser=True, storage_state=state, **self.opts)
        self.assertNotIn("storage_state", self.fake.created)
        sent = self.fake.actions[0]
        self.assertEqual(sent["kind"], "storage_state_import")
        self.assertRegex(sent["storage_state"]["path"], r"^/workspace/\.gregale-storage-state-[0-9a-f]{16}\.json$")
        self.assertTrue(sent["storage_state"]["remove"])
        rel = sent["storage_state"]["path"][len("/workspace/"):]
        self.assertEqual(json.loads(self.fake.files[rel]), state)
        with self.assertRaises(InvalidArgumentException):
            Sandbox.create("base", storage_state=state, **self.opts)

        # A failed import deletes the file it wrote.
        self.fake.action_results[2] = {"exit_code": 1, "output": "storage state: cookies is not a list"}
        with self.assertRaises(SandboxException):
            sbx.browser_load_storage_state('{"cookies":{}}')
        self.assertNotIn(self.fake.actions[1]["storage_state"]["path"][len("/workspace/"):], self.fake.files)

        # The export is read back and its file deleted.
        class Exported(dict):  # the guest writes the file the action names
            def __contains__(self, k: object) -> bool:
                return str(k).startswith(".gregale-storage-state-") or dict.__contains__(self, k)

            def __getitem__(self, k: str) -> bytes:
                return json.dumps(state).encode() if k.startswith(".gregale-storage-state-") else dict.__getitem__(self, k)

        self.fake.files = Exported(self.fake.files)
        self.fake.action_results[3] = {"exit_code": 0, "result": {"path": "x", "cookies": 1, "origins": 1, "bytes": 10}}
        self.assertEqual(sbx.browser_storage_state(), state)
        self.assertEqual(self.fake.actions[2]["kind"], "storage_state_export")
        self.assertNotIn("remove", self.fake.actions[2]["storage_state"])

    def test_browser_pdf_and_full_page_screenshot(self) -> None:
        # adr: 20261208072512 §4
        sbx = Sandbox.create("base", network="web", browser=True, **self.opts)
        self.fake.action_results = {
            1: {"exit_code": 0, "result": {"path": "/workspace/a.pdf", "bytes": 8}, "pdf_url": f"/v1/sandboxes/{ID}/actions/1/pdf"},
            2: {"exit_code": 0, "result": {"path": "/workspace/page.pdf", "bytes": 8}},
            3: {"exit_code": 0, "result": {"url": "https://a.test/"}, "screenshot_url": f"/v1/sandboxes/{ID}/actions/3/screenshot"},
            4: {"exit_code": 0, "result": {"url": "https://a.test/", "screenshot_too_large": True}},
            5: {"exit_code": 0, "result": {"url": "https://a.test/", "screenshot_withheld": True}},
        }
        pdf = sbx.browser_pdf("/workspace/a.pdf", format="A4", print_background=True, margin={"top": "1cm"})
        self.assertEqual(self.fake.actions[0], {"kind": "pdf", "pdf": {"path": "/workspace/a.pdf", "format": "A4", "print_background": True, "margin": {"top": "1cm"}}})
        self.assertEqual((pdf["path"], pdf["bytes"], pdf["data"]), ("/workspace/a.pdf", 8, b"%PDF-1.7"))
        with self.assertRaisesRegex(SandboxException, "/workspace/page.pdf"):
            sbx.browser_pdf()
        self.assertEqual(sbx.browser_screenshot(full_page=True), b"jpeg")
        self.assertEqual(self.fake.actions[2], {"kind": "snapshot", "screenshot": True, "full_page": True})
        with self.assertRaisesRegex(SandboxException, "over 1 MiB"):
            sbx.browser_screenshot(full_page=True)
        with self.assertRaisesRegex(SandboxException, "card details"):
            sbx.browser_screenshot()

    def test_browser_act(self) -> None:
        # adr: 20261211201414 §7
        sbx = Sandbox.create("base", network="web", browser=True, **self.opts)
        self.fake.action_results = {
            1: {"exit_code": 0, "result": {"url": "https://a.test/"}},
            2: {"exit_code": 0, "result": {"url": "https://a.test/"}},
            3: {"exit_code": 1, "output": "the element of selector \"#terms\" is not a checkbox, radio button or switch"},
        }
        res = sbx.browser_act("click", selector="#row", button="right", click_count=2, screenshot=None)
        self.assertEqual(res["result"], {"url": "https://a.test/"})
        sbx.browser_act("drag", ref=3, to_selector="#done")
        self.assertEqual(self.fake.actions[0], {"kind": "click", "selector": "#row", "button": "right", "click_count": 2})
        self.assertEqual(self.fake.actions[1], {"kind": "drag", "ref": 3, "to_selector": "#done"})
        with self.assertRaisesRegex(SandboxException, "not a checkbox"):
            sbx.browser_act("check", selector="#terms", checked=True)

    def test_browser_extract(self) -> None:
        # adr: 20261210083758 §4
        sbx = Sandbox.create("base", network="web", browser=True, **self.opts)
        integration = "4f6c2a51-0b8e-4c55-9d7a-2f3e1c0b9a11"
        self.fake.action_results = {
            1: {"exit_code": 0, "result": {"data": {"price": 5}, "url": "https://a.test/", "page_truncated": False,
                                            "integration_id": integration, "model": "gpt-4o-mini", "usage": {"input_tokens": 9, "output_tokens": 2, "calls": 1}}},
            2: {"exit_code": 1, "output": '{"code":"sandbox_extract_invalid_output","detail":"the answer does not match the schema"}'},
        }
        schema = {"type": "object", "properties": {"price": {"type": "number"}}}
        out = sbx.browser_extract(schema, integration_id=integration, model="gpt-4o-mini", selector="main")
        self.assertEqual(self.fake.actions[0], {"kind": "extract", "extract": {"integration_id": integration, "model": "gpt-4o-mini",
                                                                                "schema": schema, "selector": "main"}})
        self.assertEqual(out["data"], {"price": 5})
        with self.assertRaisesRegex(SandboxException, r"does not match the schema \(sandbox_extract_invalid_output\)"):
            sbx.browser_extract(schema, integration_id=integration, model="m")

    def test_foreground_commands_answer_stream_and_raise(self) -> None:
        sbx = Sandbox.create(**self.opts)
        res = sbx.commands.run("ls -la", cwd="/workspace/app", user="root", timeout=5, envs={"A": "b"})
        self.assertEqual((res.stdout, res.exit_code), ("out:ls -la", 0))
        self.assertEqual(self.fake.execs[-1], {"cmd": ["/bin/bash", "-l", "-c", "ls -la"], "workdir": "/workspace/app", "env": {"A": "b"}, "run_as": "root", "timeout_ms": 5000})
        seen: List[str] = []
        streamed = sbx.commands.run("make", on_stdout=lambda d: seen.append(f"o:{d}"), on_stderr=lambda d: seen.append(f"e:{d}"))
        self.assertEqual(seen, ["o:line 1\n", "e:warn\n"])
        self.assertEqual(streamed.stdout, "line 1\n")
        with self.assertRaises(CommandExitException) as failed:
            sbx.commands.run("false")
        self.assertEqual((failed.exception.exit_code, failed.exception.stderr), (1, "boom"))
        with self.assertRaises(UnsupportedException):
            sbx.commands.run("id", user="nobody")
        with self.assertRaises(UnsupportedException):
            sbx.commands.run("cat", stdin=True)

    def test_background_commands_give_a_pid_that_list_kill_and_wait_use(self) -> None:
        sbx = Sandbox.create(**self.opts)
        quick = sbx.commands.run("echo hi", background=True)
        self.assertEqual(quick.wait().stdout, "serving\n")
        server = sbx.commands.run("npm run server", background=True)
        self.assertEqual(server.pid, 2)
        self.assertEqual([p.pid for p in sbx.commands.list()], [2])
        self.assertTrue(sbx.commands.kill(server.pid))
        with self.assertRaises(CommandExitException) as killed:
            server.wait()
        self.assertEqual(killed.exception.exit_code, 137)
        self.assertFalse(sbx.commands.kill(99))

    def test_files_anywhere_use_the_api_and_an_old_session_uses_commands(self) -> None:
        sbx = Sandbox.create(**self.opts)
        info = sbx.files.write("notes/a.txt", "hello")
        self.assertEqual((info.name, info.path, info.type), ("a.txt", "/workspace/notes/a.txt", "file"))
        self.assertEqual(sbx.files.read("/workspace/notes/a.txt"), "hello")
        self.assertEqual(sbx.files.read("notes/a.txt", format="bytes"), b"hello")
        self.assertEqual(b"".join(sbx.files.read("notes/a.txt", format="stream")), b"hello")
        self.assertTrue(sbx.files.exists("notes/a.txt"))
        self.assertFalse(sbx.files.exists("notes/missing"))
        self.assertEqual(sbx.files.get_info("notes/a.txt").permissions, "-rw-r--r--")
        self.assertEqual([e.path for e in sbx.files.list("/workspace")], ["/workspace/notes/a.txt"])
        sbx.files.rename("notes/a.txt", "notes/b.txt")
        self.assertIn("notes/b.txt", self.fake.files)
        sbx.files.remove("notes/b.txt")
        self.assertEqual(self.fake.files, {})
        sbx.files.write_files([WriteEntry(path="x/1", data=b"1"), WriteEntry(path="x/2", data=io.BytesIO(b"2"))])
        self.assertEqual(self.fake.files, {"x/1": b"1", "x/2": b"2"})
        with self.assertRaises(NotFoundException):
            sbx.files.read("/workspace/missing")

        big = bytes(300 << 10)
        info = sbx.files.write("/tmp/big", big, user="root")
        self.assertEqual((info.name, info.path, self.fake.run_as[-1]), ("big", "/tmp/big", "root"))
        self.assertEqual(sbx.files.read("/tmp/big", format="bytes"), big)
        self.assertIsNone(self.fake.run_as[-1])
        self.assertEqual([(e.path, e.name, e.owner, e.group) for e in sbx.files.list("/tmp")], [("/tmp/big", "big", "root", "user")])
        self.assertTrue(sbx.files.exists("/workspace/../tmp/big"))
        self.assertFalse(sbx.files.exists("/root/.config"))
        self.assertFalse(sbx.files.exists("/etc/passwd/x"))
        self.assertTrue(sbx.files.make_dir("/tmp/new"))
        with self.assertRaisesRegex(SandboxException, "not a directory"):
            sbx.files.make_dir("/tmp/big")
        self.assertEqual(sbx.files.rename("/tmp/big", "/tmp/big2").path, "/tmp/big2")
        sbx.files.remove("/tmp/big2")
        self.assertEqual(self.fake.execs, [])
        # Another filesystem: the rename is a move.
        sbx.files.write("/tmp/there", "x")
        sbx.files.write("a", "x")
        sbx.files.rename("a", "/tmp/there")
        self.assertEqual(self.fake.execs[-1]["cmd"][-1], "mv -T -- '/workspace/a' '/tmp/there'")
        with self.assertRaises(UnsupportedException):
            sbx.files.list("/etc", user="nobody")

        self.fake.inside_only = True
        self.assertEqual(sbx.files.read("/home/user/outside.txt"), "outside")
        sbx.files.write("/home/user/x.txt", "abc")
        self.assertRegex(self.fake.execs[-1]["cmd"][-1], r"base64 -d > '/home/user/x.txt'")
        with self.assertRaises(UnsupportedException):
            sbx.files.write("/tmp/big", bytes(300 << 10))
        with self.assertRaises(UnsupportedException):
            sbx.files.list("/etc")
        before = len(self.fake.execs)
        with self.assertRaises(UnsupportedException):
            sbx.files.rename("/tmp/a", "/tmp/b")
        self.assertEqual(len(self.fake.execs), before)

    # adr: 20270101094500 — a read is held open until there is output, and a
    # session that cannot hold one is polled.
    def test_command_output_is_waited_for(self) -> None:
        for waits, want in (("yes", ["output", "output"]), ("no", ["output", None]), ("busy", ["output", None])):
            with self.subTest(waits):
                self.fake.waits, self.fake.reads = waits, []
                sbx = Sandbox.create(**self.opts)
                self.assertEqual(sbx.commands.run("echo hi", background=True).wait().stdout, "serving\n")
                self.assertEqual([r.get("wait_for") for r in self.fake.reads][: len(want)], want)
        self.fake.waits, self.fake.reads = "yes", []
        sbx = Sandbox.create(**{**self.opts, "request_timeout": 4})
        sbx.commands.run("echo hi", background=True).wait()
        self.assertEqual(self.fake.reads[0]["wait_ms"], "2000")

    def test_watch_dir_collects_changes(self) -> None:
        sbx = Sandbox.create(**self.opts)
        handle = sbx.files.watch_dir("/workspace/src", recursive=True, timeout=5)
        deadline = time.time() + 5
        events: List[FilesystemEvent] = []
        while len(events) < 2 and time.time() < deadline:
            events += handle.get_new_events()
            time.sleep(0.01)
        handle.stop()
        self.assertEqual(
            events,
            [FilesystemEvent("a.txt", FilesystemEventType.CREATE), FilesystemEvent("sub", FilesystemEventType.REMOVE)],
        )
        self.assertEqual(self.fake.watches[0], {"path": "src", "recursive": "true", "timeout_ms": "5000"})
        with self.assertRaises(NotFoundException):
            sbx.files.watch_dir("gone")
        with self.assertRaises(UnsupportedException):
            sbx.files.watch_dir("/etc")
        # Without a timeout the watch ends after 60 s, as in E2B and the TS shim.
        sbx.files.watch_dir("/workspace/src").stop()
        self.assertEqual(self.fake.watches[-1]["timeout_ms"], "60000")

    def test_watch_stop_wakes_an_idle_reader(self) -> None:
        # A urllib response over a socket that never sends: stop must not wait
        # for the next keepalive.
        ours, theirs = socket.socketpair()
        self.addCleanup(theirs.close)

        class Res:
            def __init__(self) -> None:
                self.fp = ours.makefile("rb")

            def __iter__(self) -> Any:
                return iter(self.fp)

            def close(self) -> None:
                self.fp.close()
                ours.close()

        res = Res()
        handle = WatchHandle(res, filesystem_module._sse_events(res))
        time.sleep(0.05)  # the reader is now blocked on the socket
        start = time.time()
        handle.stop()
        self.assertLess(time.time() - start, 2)
        self.assertFalse(handle._thread.is_alive())

    def test_connect_list_set_timeout_and_kill(self) -> None:
        first = Sandbox.create(**self.opts)
        again = Sandbox.connect(first.sandbox_id, **self.opts)
        self.assertEqual(again.get_host(8080), f"8080-{ID}.preview.test")
        # A port's public TCP address survives connect from another process.
        self.assertEqual(again.get_tcp_address(5432), "tcp.test:55432")
        page = Sandbox.list(query=SandboxQuery(metadata={"team": "evals"}), **self.opts)
        items = page.next_items()
        self.assertEqual([(i.sandbox_id, i.state, i.memory_mb, i.metadata["team"]) for i in items], [(ID, SandboxState.RUNNING, 2048, "evals")])
        self.assertFalse(page.has_next)
        self.assertEqual(items[0].end_at, datetime(2026, 11, 5, 4, 0, 0, 123456, tzinfo=timezone.utc))
        self.assertEqual(Sandbox.get_info(ID, **self.opts).template_id, "codex")
        self.assertEqual(again.create_snapshot(workspace_only=True).snapshot_id, "snap-1")
        again.set_timeout(60)
        self.assertEqual(self.fake.patched, {"idle_timeout_s": 60})
        Sandbox.set_timeout(ID, 90, **self.opts)
        self.assertEqual(self.fake.patched, {"idle_timeout_s": 90})
        self.assertTrue(again.is_running())
        self.assertTrue(again.kill())
        self.assertEqual(self.fake.deleted, 1)
        self.assertFalse(again.is_running())
        self.assertFalse(Sandbox.kill(ID, **self.opts))
        with self.assertRaises(SandboxNotFoundException):
            Sandbox.connect(MISSING, **self.opts)
        with self.assertRaisesRegex(Exception, "not a Gregale sandbox ID"):
            Sandbox.connect("../../v1/keys", **self.opts)

    def test_context_manager_closes_the_session(self) -> None:
        with Sandbox.create(**self.opts) as sbx:
            sbx.commands.run("true")
        self.assertEqual(self.fake.deleted, 1)

    # adr: 20261224140700 — allowed_ips is sent only when set, and a control
    # plane that ignores it is an error.
    def test_ip_allowlists_on_ports(self) -> None:
        sbx = Sandbox.create(**self.opts)
        sbx.expose_port(3000, allowed_ips=["203.0.113.0/24"])
        sbx.expose_port(3000)
        sbx.expose_port(3000, allowed_ips=[])
        self.assertEqual(self.fake.ports, [
            {"port": 3000, "visibility": "private", "allowed_ips": ["203.0.113.0/24"]},
            {"port": 3000, "visibility": "private"},
            {"port": 3000, "visibility": "private", "allowed_ips": []},
        ])
        self.fake.ignore_allowlist = True
        with self.assertRaisesRegex(SandboxException, "did not restrict"):
            sbx.expose_port(3000, allowed_ips=["203.0.113.7"])

    # adr: 20261027090013 item 17 — tcp on expose_port is sent only when
    # set: left out, the server keeps the port's public TCP port.
    def test_public_tcp_ports(self) -> None:
        sbx = Sandbox.create(**self.opts)
        with self.assertRaisesRegex(SandboxException, "tcp=True"):
            sbx.get_tcp_address(5432)
        self.assertEqual(sbx.expose_port(5432, tcp=True), f"5432-{ID}.preview.test")
        self.assertEqual(sbx.get_tcp_address(5432), "tcp.test:55432")
        sbx.expose_port(5432, tcp=False)
        with self.assertRaises(SandboxException):
            sbx.get_tcp_address(5432)
        sbx.expose_port(3000)
        self.assertEqual(self.fake.ports, [
            {"port": 5432, "visibility": "private", "tcp": True},
            {"port": 5432, "visibility": "private", "tcp": False},
            {"port": 3000, "visibility": "private"},
        ])
        self.fake.tcp_answer = ""
        with self.assertRaisesRegex(SandboxException, "stays exposed"):
            sbx.expose_port(6379, tcp=True)
        # An apid that ignores tcp=False still answers the address.
        self.fake.tcp_answer = None
        sbx.expose_port(5432, tcp=True)
        self.fake.keep_tcp = True
        with self.assertRaisesRegex(SandboxException, "did not give up"):
            sbx.expose_port(5432, tcp=False)
        # A killed session's addresses may go to another session.
        sbx.kill()
        with self.assertRaises(SandboxException):
            sbx.get_tcp_address(5432)

    def test_unsupported_calls_name_the_call_and_the_alternative(self) -> None:
        sbx = Sandbox.create(**self.opts)
        with self.assertRaisesRegex(UnsupportedException, "freeze on their own"):
            sbx.beta_pause()
        with self.assertRaisesRegex(UnsupportedException, "background=True"):
            sbx.commands.run("cat", stdin=True)

    # adr: 20261027090013 step 12 — a terminal is a background command on a
    # pty, driven through its input; background commands take stdin.
    def test_a_filesystem_pause_sends_its_mode(self) -> None:
        sbx = Sandbox.create(kind="persistent", **self.opts)
        self.assertTrue(sbx.pause(mode="filesystem"))
        Sandbox.connect(ID, **self.opts)
        self.assertTrue(Sandbox.pause(ID, keep_memory=False, **self.opts))
        Sandbox.connect(ID, **self.opts)
        self.assertTrue(sbx.beta_pause())
        self.assertEqual(self.fake.pause_bodies, [{"mode": "filesystem"}, {"mode": "filesystem"}, {}])
        with self.assertRaises(InvalidArgumentException):
            sbx.pause(mode="full", keep_memory=True)
        with self.assertRaises(InvalidArgumentException):
            sbx.pause(mode="disk")

    # adr: 20261227171500 — E2B's paused retention, in seconds.
    def test_a_paused_retention_is_set_at_create_and_changed_later(self) -> None:
        sbx = Sandbox.create(kind="persistent", lifecycle={"paused_retention": 7 * 86_400}, **self.opts)
        assert self.fake.created is not None
        self.assertEqual(self.fake.created["paused_retention_s"], 604_800)
        sbx.set_paused_retention(3600)
        self.assertEqual(self.fake.patched, {"paused_retention_s": 3600})
        # None keeps it until it is killed.
        Sandbox.set_paused_retention(ID, None, **self.opts)
        self.assertEqual(self.fake.patched, {"paused_retention_s": 3_153_600_000})
        Sandbox.create(kind="persistent", lifecycle={"paused_retention": None}, **self.opts)
        self.assertEqual(self.fake.created["paused_retention_s"], 3_153_600_000)
        for bad in (0, -1, True, 3600.5, "3600"):
            with self.assertRaises(InvalidArgumentException):
                sbx.set_paused_retention(bad)  # type: ignore[arg-type]
        with self.assertRaises(InvalidArgumentException):
            Sandbox.create(kind="persistent", lifecycle={"on_timeout": "kill"}, **self.opts)

    def test_a_persistent_session_pauses_resumes_on_connect_and_forks(self) -> None:
        sbx = Sandbox.create(kind="persistent", volume_gb=10, vcpu=2, **self.opts)
        assert self.fake.created is not None
        self.assertEqual((self.fake.created["kind"], self.fake.created["volume_gb"], self.fake.created["vcpu"]), ("persistent", 10, 2))
        self.assertTrue(sbx.beta_pause())
        self.assertEqual(self.fake.state, "paused")
        self.assertEqual(sbx.get_info().state, SandboxState.PAUSED)
        self.assertFalse(sbx.is_running())
        self.assertFalse(Sandbox.pause(ID, **self.opts), "already paused")
        items = Sandbox.list(query=SandboxQuery(state=[SandboxState.PAUSED]), **self.opts).next_items()
        self.assertEqual([(i.sandbox_id, i.state) for i in items], [(ID, SandboxState.PAUSED)])
        back = Sandbox.connect(ID, **self.opts)
        self.assertEqual(self.fake.controls, ["/pause", "/resume"])
        self.assertTrue(back.is_running())
        forks = back.fork(1, name="idea", metadata={"run": "a"})
        self.assertEqual(self.fake.fork_req, {"count": 1, "name": "idea", "labels": {"run": "a"}})
        self.assertEqual([f.sandbox_id for f in forks], [FORK])
        # One that fails to start is closed: its name is free for a retry.
        self.fake.fork_state = "failed"
        with self.assertRaises(SandboxException):
            back.fork(1, name="idea")
        self.assertEqual(self.fake.forks_deleted, 1)

    # adr: 20261218140941 amendment 20 — the target's data plane makes the
    # transfer; the source is named with its own token.
    def test_transfer_to_brings_a_forks_changes_into_its_source(self) -> None:
        bodies: List[Dict[str, Any]] = []
        inner = self.opts["transport"]

        def transport(method: str, url: str, headers: Dict[str, str], body: Optional[bytes], timeout: Optional[float]) -> Any:
            if urlsplit(url).path != f"/v1/sandboxes/{ID}/files:transfer":
                return inner(method, url, headers, body, timeout)
            bodies.append(json.loads(body or b"{}"))
            answer: Dict[str, Any] = {"from": FORK, "to": ID, "applied": len(bodies) == 1, "changes": [{"op": "put", "path": "a", "version": "f:1"}], "written": 1, "left_out": ["b"]}
            if len(bodies) > 1:
                answer["held_deletes"] = {"side": "pull", "lost": 60, "of": 80, "paths": ["x"]}
                answer["conflicts"] = [{"path": "c", "from": "f:1", "to": "f:2", "base": "-"}]
            return FakeResponse(200, json.dumps(answer).encode())

        opts = {**self.opts, "transport": transport}
        sbx = Sandbox.create(kind="persistent", **opts)
        (fork,) = sbx.fork()
        res = fork.transfer_to(sbx, dir="/workspace/app", only=["a", SyncSelected("src", "f:2")], merge=False)
        self.assertEqual(bodies[0]["from"], {"sandbox_id": FORK, "token": "sbx-1", "path": "app"})
        self.assertEqual((bodies[0]["path"], bodies[0]["no_merge"], bodies[0]["only"]), ("app", True, [{"path": "a"}, {"path": "src", "version": "f:2"}]))
        self.assertTrue(res.applied)
        self.assertEqual((res.changes[0].path, res.left_out, res.held_deletes), ("a", ["b"], None))
        res = fork.transfer_to(sbx, to_dir="/workspace/other", on_conflict="from", dry_run=True)
        assert res.held_deletes is not None
        self.assertEqual((res.applied, res.held_deletes.lost, res.conflicts[0].to_version), (False, 60, "f:2"))
        self.assertEqual((bodies[1]["path"], bodies[1]["on_conflict"], bodies[1]["dry_run"]), ("other", "from", True))
        with self.assertRaises(ValueError):
            fork.transfer_to(sbx, dir="/etc")

    # adr: 20261209094558 amendment 1 — a resume refused because a written
    # volume's newer copy went with its node raises at once; the flag sends
    # the owner's acceptance.
    def test_connect_needs_accept_for_an_older_volume_version(self) -> None:
        sbx = Sandbox.create(kind="persistent", **self.opts)
        sbx.beta_pause()
        self.fake.refuse_resume = True
        with self.assertRaisesRegex(VolumeVersionBehindException, "sandbox_volume_version_behind"):
            Sandbox.connect(ID, **self.opts)
        self.assertEqual(self.fake.state, "paused")
        back = Sandbox.connect(ID, accept_older_volume_versions=True, **self.opts)
        self.assertEqual(self.fake.resume_bodies, [{}, {"accept_older_volume_versions": True}])
        self.assertTrue(back.is_running())

    # adr: 20261122132055 §1 — an answer whose call resumed the session
    # carries a fresh token, which the next calls use without reading the
    # session; an upload refused with a fresh token is sent again with it.
    def test_a_fresh_token_from_the_data_plane_is_used_for_the_next_calls(self) -> None:
        seen: List[str] = []
        reads = [0]
        refuse_upload = [True]
        expires = (datetime.now(timezone.utc) + timedelta(minutes=15)).isoformat().replace("+00:00", "Z")
        fresh = {"x-gregale-sandbox-token": "sbx-2", "x-gregale-sandbox-token-expires-at": expires}

        def transport(method: str, url: str, headers: Dict[str, str], body: Optional[bytes], timeout: Optional[float]) -> FakeResponse:
            auth = headers.get("Authorization", "")
            path = urlsplit(url).path
            if auth == "Bearer key-1" and method == "GET" and path == f"/v1/sandboxes/{ID}":
                reads[0] += 1
            if not auth.startswith("Bearer sbx-"):
                return self.fake(method, url, headers, body, timeout)
            seen.append(auth[7:])
            if method == "PUT" and path.endswith("/files") and refuse_upload[0]:
                refuse_upload[0] = False
                res = js(503, {"status": 503, "code": "sandbox_not_ready"})
                res.headers.update({"Retry-After": "0", **fresh})
                return res
            res = self.fake(method, url, {**headers, "Authorization": "Bearer sbx-1"}, body, timeout)
            if auth == "Bearer sbx-1":
                res.headers.update(fresh)  # this call resumed the session onto a new VM
            return res

        sbx = Sandbox.create(**{**self.opts, "transport": transport})
        seen.clear()
        sbx.commands.run("echo one")
        sbx.commands.run("echo two")
        self.assertEqual(seen, ["sbx-1", "sbx-2"])
        before = reads[0]
        sbx.files.write("notes/b.txt", "hi")
        self.assertEqual(seen[2:], ["sbx-2", "sbx-2"])
        self.assertEqual(reads[0], before, "the retry read the session")

    # adr: 20261027090013 amendment "file links" — download_url and upload_url
    # give an absolute link to one /workspace file; other paths are refused.
    def test_download_url_and_upload_url_link_one_workspace_file(self) -> None:
        sbx = Sandbox.create(**self.opts)
        self.assertEqual(sbx.download_url("/workspace/out/report.pdf"), f"{API}/v1/sandboxes/{ID}/files:download?gregale_file_token=sbxf1.tok")
        self.assertEqual(sbx.upload_url("in/data.csv", use_signature_expiration=60), f"{API}/v1/sandboxes/{ID}/files:upload?gregale_file_token=sbxf1.tok")
        self.assertEqual(self.fake.links, [{"path": "out/report.pdf", "op": "read"}, {"path": "in/data.csv", "op": "write", "expires_in_s": 60}])
        with self.assertRaises(UnsupportedException):
            sbx.download_url("/etc/passwd")
        with self.assertRaises(UnsupportedException):
            sbx.upload_url("/workspace")
        # E2B's order: path, user, use_signature_expiration. A user passed
        # positionally is ignored, not sent as the expiry.
        self.assertEqual(sbx.download_url("/workspace/out/report.pdf", "user"), f"{API}/v1/sandboxes/{ID}/files:download?gregale_file_token=sbxf1.tok")
        self.assertEqual(self.fake.links[-1], {"path": "out/report.pdf", "op": "read"})
        with self.assertRaises(UnsupportedException):
            sbx.upload_url()

    def test_a_terminal_is_driven_through_its_input(self) -> None:
        sbx = Sandbox.create(**self.opts)
        term = sbx.pty.create(PtySize(rows=24, cols=80))
        req = self.fake.execs[-1]
        self.assertEqual((req["tty"], req["background"], req["rows"], req["cols"], req["cmd"]), (True, True, 24, 80, ["/bin/bash", "-i", "-l"]))
        sbx.pty.send_stdin(term.pid, b"ls\n")
        sbx.pty.resize(term.pid, PtySize(rows=40, cols=120))
        self.assertEqual(self.fake.inputs, [
            {"handle": "c1", "data": base64.b64encode(b"ls\n").decode()},
            {"handle": "c1", "rows": 40, "cols": 120},
        ])
        seen: List[bytes] = []
        term.wait(on_pty=seen.append)
        self.assertEqual(seen, [b"$ "])
        self.assertTrue(sbx.pty.kill(term.pid))

    # adr: 20261027090013 step 14 — run_code answers results, logs, errors
    # and the run's value, streams to handlers, and manages contexts.
    def test_run_code_and_contexts(self) -> None:
        sbx = Sandbox.create("code-interpreter", **self.opts)
        self.assertEqual(self.fake.created, {"preset": "code-interpreter"})
        run = sbx.run_code("x + 2")
        self.assertEqual((run.text, run.execution_count, run.logs.stdout), ("42", 2, ["hi\n"]))
        self.assertEqual(run.results[0].png, "iVBORw0KGgo=")
        self.assertEqual(run.results[0].formats(), ["text", "png"])
        seen: List[str] = []
        failed = sbx.run_code(
            "1/0",
            on_stdout=lambda m: seen.append(f"out:{m.line}"),
            on_result=lambda r: seen.append(f"result:{r.text}"),
            on_error=lambda e: seen.append(f"error:{e.name}"),
        )
        self.assertEqual(failed.error.name, "ZeroDivisionError")
        self.assertEqual(seen, ["out:hi\n", "result:<Figure>", "result:42", "error:ZeroDivisionError"])
        ctx = sbx.create_code_context(cwd="/workspace/app")
        sbx.run_code("y = 1", context=ctx, timeout=5)
        self.assertEqual(self.fake.code[-1], {"code": "y = 1", "context": "abc123", "timeout_ms": 5000})
        self.assertEqual([c.id for c in sbx.list_code_contexts()], ["default"])
        sbx.restart_code_context(ctx)
        sbx.remove_code_context("abc123")
        self.assertEqual(self.fake.code[-2:], [{"POST": "/code/contexts/abc123/restart"}, {"DELETE": "/code/contexts/abc123"}])
        sbx.run_code("echo $A", language="bash", envs={"A": "1"})
        self.assertEqual(self.fake.code[-1], {"code": "echo $A", "language": "bash", "envs": {"A": "1"}})
        with self.assertRaises(InvalidArgumentException):
            sbx.run_code("1", language="bash", context="abc123")

    # adr: 20261027090013 step 14 — a result streamed as an "output" event
    # reaches on_result as it comes; the rest come once the run ends.
    def test_run_code_streams_results(self) -> None:
        self.fake.stream_outputs = True
        sbx = Sandbox.create("code-interpreter", **self.opts)
        seen: List[str] = []
        run = sbx.run_code(
            "1/0",
            on_stdout=lambda m: seen.append(f"out:{m.line}"),
            on_result=lambda r: seen.append(f"result:{r.text}"),
            on_error=lambda e: seen.append(f"error:{e.name}"),
        )
        self.assertEqual(seen, ["out:hi\n", "result:<Figure>", "out:late\n", "result:42", "error:ZeroDivisionError"])
        self.assertEqual([r.text for r in run.results], ["<Figure>", "42"])
        self.assertEqual(run.logs.stdout, ["hi\n", "late\n"])
        only: List[str] = []
        sbx.run_code("x", on_result=lambda r: only.append(r.text or ""))
        self.assertEqual(only, ["<Figure>", "42"])

    def test_background_commands_take_stdin(self) -> None:
        sbx = Sandbox.create(**self.opts)
        cat = sbx.commands.run("cat", background=True, stdin=True)
        sbx.commands.send_stdin(cat.pid, "hello")
        cat.send_stdin(" world")
        sbx.commands.close_stdin(cat.pid)
        self.assertEqual(self.fake.inputs, [
            {"handle": "c1", "data": base64.b64encode(b"hello").decode()},
            {"handle": "c1", "data": base64.b64encode(b" world").decode()},
            {"handle": "c1", "eof": True},
        ])
        with self.assertRaises(NotFoundException):
            sbx.commands.send_stdin(42, "x")

    # A poll reads whatever the command has written, so it can end inside a character.
    def test_background_output_keeps_characters_that_two_polls_cut(self) -> None:
        text = "é🎉\n".encode()
        polls = [text[:1], text[1:4], text[4:], b""]
        offset = 0
        inner = self.opts["transport"]

        def cut(method: str, url: str, *args: Any) -> Any:
            nonlocal offset
            if method != "GET" or not urlsplit(url).path.endswith("/exec/c1"):
                return inner(method, url, *args)
            chunk = polls.pop(0)
            offset += len(chunk)
            data = base64.b64encode(chunk).decode()
            return js(200, {"handle": "c1", "running": len(polls) > 1, "exit_code": 0, "stdout": data, "stderr": data,
                            "stdout_offset": offset, "stderr_offset": offset, "skipped_output": not polls})

        sbx = Sandbox.create(**{**self.opts, "transport": cut})
        cmd = sbx.commands.run("worker", background=True)
        seen: List[str] = []
        self.assertFalse(cmd.truncated)
        result = cmd.wait(on_stdout=seen.append)
        self.assertEqual((result.stdout, result.stderr, result.truncated), ("é🎉\n", "é🎉\n", True))
        self.assertEqual(seen, ["é", "🎉\n"])

    def test_dropped_polls_are_asked_again_and_a_refusal_is_not(self) -> None:
        inner = self.opts["transport"]
        asked: List[str] = []

        def flaky(method: str, url: str, *args: Any) -> Any:
            if method != "GET" or "/exec/" not in urlsplit(url).path:
                return inner(method, url, *args)
            asked.append(url)
            step = steps.pop(0) if steps else {}
            if isinstance(step, Exception):
                raise step
            if isinstance(step, int):
                return js(step, {"code": "x", "detail": "no"})
            at = 3
            return js(200, {"handle": "c1", "running": bool(steps), "exit_code": 0, "stdout_offset": at, "stderr_offset": 0, **step})

        out = {"stdout": base64.b64encode(b"abc").decode()}
        sbx = Sandbox.create(**{**self.opts, "transport": flaky})
        with mock.patch("gregale_sandbox_e2b.commands.RETRY_S", 0), mock.patch("gregale_sandbox_e2b.commands.POLL_S", 0):
            steps: List[Any] = [ConnectionResetError(), 502, out, http.client.IncompleteRead(b""), TimeoutError(), {}]
            self.assertEqual(sbx.commands.run("worker", background=True).wait().stdout, "abc")
            for refusal, tries in ((409, 1), (404, 1), (502, 6)):
                asked.clear()
                steps = [refusal] * 6
                with self.assertRaises(SandboxException):
                    sbx.commands.run("worker", background=True).wait()
                self.assertEqual(len(asked), tries, refusal)

    def test_a_background_start_whose_answer_was_lost_is_repeated_with_its_key(self) -> None:
        inner = self.opts["transport"]
        bodies: List[Any] = []

        def lossy(method: str, url: str, headers: Any, body: Any, timeout: Any) -> Any:
            res = inner(method, url, headers, body, timeout)
            if method == "POST" and urlsplit(url).path.endswith("/exec"):
                bodies.append(json.loads(body))
                if len(bodies) in (1, 4):
                    raise ConnectionResetError()
            return res

        sbx = Sandbox.create(**{**self.opts, "transport": lossy})
        with mock.patch("gregale_sandbox_e2b.commands.RETRY_S", 0):
            sbx.commands.run("worker", background=True)
            sbx.commands.run("worker", background=True)
            self.assertEqual(bodies[0], bodies[1])
            self.assertNotEqual(bodies[1]["idempotency_key"], bodies[2]["idempotency_key"])
            # A foreground command may have run, so it is never repeated.
            with self.assertRaises(ConnectionResetError):
                sbx.commands.run("once")
        self.assertEqual(len(bodies), 4)
        self.assertNotIn("idempotency_key", bodies[3])

    def test_lost_stdout_is_told_apart_from_lost_stderr(self) -> None:
        inner = self.opts["transport"]
        for stream, want in (("stdout", True), ("stderr", False)):

            def lossy(method: str, url: str, *args: Any) -> Any:
                if method != "GET" or "/exec/" not in urlsplit(url).path:
                    return inner(method, url, *args)
                at = {"stdout_offset": 0, "stderr_offset": 0, f"{stream}_offset": 10}
                return js(200, {"handle": "c1", "running": False, "exit_code": 0, "skipped_output": True, stream: base64.b64encode(b"tail").decode(), **at})

            cmd = Sandbox.create(**{**self.opts, "transport": lossy}).commands.run("worker", background=True)
            next(iter(cmd))
            self.assertEqual((cmd.truncated, cmd.stdout_truncated), (True, want))

    def test_a_background_command_that_was_stopped_is_not_a_success(self) -> None:
        inner = self.opts["transport"]
        for end, code, error in (({"signal": 9}, 137, None), ({"exit_code": -1, "signal": 9, "timed_out": True}, -1, "the command timed out")):

            def stopped(method: str, url: str, *args: Any) -> Any:
                if method != "GET" or "/exec/" not in urlsplit(url).path:
                    return inner(method, url, *args)
                return js(200, {"handle": "c1", "running": False, "stdout_offset": 0, "stderr_offset": 0, **end})

            sbx = Sandbox.create(**{**self.opts, "transport": stopped})
            with self.assertRaises(CommandExitException) as raised:
                sbx.commands.run("worker", background=True).wait()
            self.assertEqual((raised.exception.exit_code, raised.exception.error), (code, error))

    def test_an_image_domain_rules_and_an_argument_list_pass_through(self) -> None:
        sbx = Sandbox.create(**self.opts, image="ghcr.io/acme/task:1", allow=["pypi.org"], deny=["evil.test"])
        self.assertEqual(self.fake.created, {"image": "ghcr.io/acme/task:1", "network": {"mode": "web", "allow": ["pypi.org"], "deny": ["evil.test"]}})
        sbx.commands.run(["printenv", "PATH"])
        self.assertEqual(self.fake.execs[-1]["cmd"], ["printenv", "PATH"])
        with self.assertRaises(InvalidArgumentException):
            Sandbox.create("mine", **self.opts, image="x")
        with self.assertRaises(InvalidArgumentException):
            Sandbox.create(**self.opts, network="none", allow=["pypi.org"])

    # adr: 20261122132055 §3 — a background command may ask for SIGUSR2 in forks.
    def test_background_commands_may_ask_to_reseed_in_forks(self) -> None:
        sbx = Sandbox.create(**self.opts)
        sbx.commands.run("worker", background=True, reseed_on_fork=True)
        self.assertIs(self.fake.execs[-1].get("reseed_on_fork"), True)
        sbx.commands.run("other", background=True)
        self.assertNotIn("reseed_on_fork", self.fake.execs[-1])
        before = len(self.fake.execs)
        with self.assertRaises(UnsupportedException):
            sbx.commands.run("worker", reseed_on_fork=True)
        self.assertEqual(len(self.fake.execs), before)


if __name__ == "__main__":
    unittest.main()
