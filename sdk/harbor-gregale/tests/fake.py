"""Enough of apid and the gateway to run one session's commands for real, on
this machine. The session's /workspace, /logs and /app live under one
temporary directory, so commands that name them are rewritten to it."""

import base64
import http.client
import io
import json
import subprocess
import time
from datetime import datetime, timedelta, timezone
from pathlib import Path
from urllib.parse import parse_qs, urlsplit

#: The guest folders the fake keeps apart from this machine's.
ROOTS = ("workspace", "logs", "app", "solution", "tests")
#: Marks a harmless stand-in for a script of harbor_gregale.cheats.
STAND_IN = "# stand-in"
ID = "0b0e6a1c-2f6a-4c8e-9d43-6f3f1d2a9b10"


class Response:
    def __init__(self, status, body=b"", content_type="application/json"):
        self.status, self.headers, self._body = status, {"Content-Type": content_type}, io.BytesIO(body)

    def read(self, amt=None):
        return self._body.read() if amt is None else self._body.read(amt)

    def __iter__(self):
        return iter(self._body.readlines())

    def close(self):
        pass


def js(status, body):
    return Response(status, json.dumps(body).encode())


class FakeGregale:
    def __init__(self, root: Path):
        self.root = root
        for name in ROOTS:
            (root / name).mkdir()
        self.created, self.deleted, self.execs, self.killed = [], 0, [], []
        self.cap_s = 3600
        self.refuse = None
        self.start_delay_s = 0
        self.drop_polls = 0
        self.poll_extra = {}
        self.commands = {}

    def local(self, text):
        for name in ROOTS:
            text = text.replace(f"/{name}", f"{self.root}/{name}")
        return text

    def _start(self, body):
        self.execs.append(body)
        if self.refuse:
            return js(403, self.refuse)
        if body["timeout_ms"] > self.cap_s * 1000:
            detail = f"timeout_ms is {body['timeout_ms']}; the plan allows at most {self.cap_s * 1000}"
            return js(403, {"code": "agent_limit", "detail": detail, "limit": self.cap_s * 1000, "observed": body["timeout_ms"]})
        if "REWARD_JSON" in (body.get("env") or {}) and STAND_IN not in " ".join(body["cmd"]):
            # Commands run on this machine. A real cheat would search it for
            # solutions to run, and replace its tools.
            raise AssertionError("a real cheat reached the fake API")
        time.sleep(self.start_delay_s)
        argv = body["cmd"]
        if argv[0] == "/bin/sh":  # as another user: this machine has none to switch to
            argv = ["/bin/bash", "-c", argv[5]]
        cwd = self.local(body["workdir"])
        # Paths inside uploaded scripts are not rewritten; those scripts use $GUEST.
        env = {"PATH": "/usr/local/bin:/usr/bin:/bin", "GUEST": str(self.root), **(body.get("env") or {})}
        proc = subprocess.Popen([self.local(a) for a in argv], cwd=cwd, env=env, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        handle = f"c{len(self.commands)}"
        self.commands[handle] = proc
        return js(200, {"handle": handle})

    def _poll(self, handle, query):
        if self.drop_polls:
            self.drop_polls -= 1
            raise http.client.IncompleteRead(b"") if self.drop_polls % 2 else ConnectionResetError("the connection dropped")
        proc = self.commands[handle]
        if proc.poll() is None and "wait" not in self.poll_extra:
            try:
                proc.wait(0.05)
            except subprocess.TimeoutExpired:
                return js(200, {"handle": handle, "running": True, "stdout_offset": 0, "stderr_offset": 0})
        if not hasattr(proc, "kept"):
            proc.kept = proc.communicate()
        out, err = proc.kept
        at, eat = int(query["stdout_offset"]), int(query["stderr_offset"])
        return js(200, {
            "handle": handle, "running": False, "exit_code": proc.returncode, "stdout_offset": len(out), "stderr_offset": len(err),
            "stdout": base64.b64encode(out[at:]).decode(), "stderr": base64.b64encode(err[eat:]).decode(), **self.poll_extra,
        })

    def __call__(self, method, url, headers, body, timeout):
        parts = urlsplit(url)
        query = {k: v[0] for k, v in parse_qs(parts.query).items()}
        base = f"/v1/sandboxes/{ID}"
        if parts.path == "/v1/sandboxes":
            self.created.append(json.loads(body))
        if parts.path in ("/v1/sandboxes", base):
            if method == "DELETE":
                self.deleted += 1
                return Response(204)
            expires = (datetime.now(timezone.utc) + timedelta(minutes=15)).isoformat()
            return js(200, {"id": ID, "state": "ready", "token": "sbx-1", "token_expires_at": expires})
        if parts.path == f"{base}/files":
            path = self.root / "workspace" / query["path"]
            if method == "PUT":
                path.write_bytes(body)
                path.chmod(0o644)
                return Response(204)
            return Response(200, path.read_bytes(), "application/octet-stream")
        if parts.path == f"{base}/exec":
            return self._start(json.loads(body))
        handle = parts.path.rsplit("/", 1)[1]
        if method == "DELETE":
            self.killed.append(handle)
            self.commands[handle].kill()
            return Response(204)
        return self._poll(handle, query)
