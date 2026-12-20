"""Live smoke test: the Agents SDK client against a real Gregale.

Run by `make sandbox-adapters-smoke` (and the TestSandboxAdapters journey)
with GREGALE_API_KEY, GREGALE_API_BASE and, optionally, GREGALE_SMOKE_LABEL.
It creates a session with a manifest, drives the SDK's session calls,
round-trips the workspace through persist and hydrate, resumes from the
serialized state, checks a private preview port where previews are on, and
closes the session whatever happens. It prints one line per check.
"""

import asyncio
import http.cookiejar
import io
import json
import os
import sys
import urllib.error
import urllib.request
from pathlib import Path

from agents.sandbox import Manifest
from agents.sandbox.entries import File
from agents.sandbox.errors import (
    ExposedPortUnavailableError,
    WorkspaceReadNotFoundError,
)
from openai_agents_gregale import GregaleSandboxClient, GregaleSandboxClientOptions

PORT = 8000


def check(name: str, ok: bool, detail: object = "") -> None:
    print(f"{'ok  ' if ok else 'FAIL'} {name}{'' if ok else f': {detail!r}'}", flush=True)
    if not ok:
        raise SystemExit(1)


async def main() -> None:
    label = os.environ.get("GREGALE_SMOKE_LABEL")
    client = GregaleSandboxClient(envs={"SMOKE_SECRET": "s3cret"})
    options = GregaleSandboxClientOptions(template="codex", metadata={"e2ej": label} if label else None, exposed_ports=(PORT,))
    session = await client.create(manifest=Manifest(entries={"task.md": File(content=b"smoke task\n")}), options=options)
    try:
        await session.start()
        check("manifest materialized", (await session.read(Path("task.md"))).read() == b"smoke task\n")
        r = await session.exec("echo hello; echo \"$SMOKE_SECRET\"", shell=True)
        check("exec with client envs", r.exit_code == 0 and r.stdout == b"hello\ns3cret\n", r.stdout)
        r = await session.exec("exit 3", shell=True)
        check("non-zero exit is a result", r.exit_code == 3)
        r = await session.exec("id -u", user="root")
        check("exec as root", r.stdout.strip() == b"0", r.stdout)
        await session.write(Path("src/app.py"), io.BytesIO(b"print('gregale')\n"))
        r = await session.exec("python3 src/app.py", shell=True)
        check("write then run", r.stdout == b"gregale\n", r.stdout)
        try:
            await session.read(Path("nope.txt"))
            check("missing file raises", False)
        except WorkspaceReadNotFoundError:
            check("missing file raises", True)

        await session.exec("touch root-owned.txt", user="root")
        archive = (await session.persist_workspace()).read()
        check("persist (with a root-owned file)", len(archive) > 0)
        await session.exec("rm -rf src task.md", user="root")
        await session.hydrate_workspace(io.BytesIO(archive))
        check("hydrate", (await session.read(Path("src/app.py"))).read() == b"print('gregale')\n")
        r = await session.exec("test -w src/app.py && test -w root-owned.txt", shell=True)
        check("hydrated files belong to the workspace user", r.exit_code == 0, r.stderr)

        payload = client.serialize_session_state(session.state)
        token = (session._inner.sandbox._sync._conn._token or ("",))[0]
        text = json.dumps(payload)
        check("state holds neither the token nor the envs", "s3cret" not in text and (not token or token not in text))
        resumed = await client.resume(client.deserialize_session_state(json.loads(json.dumps(payload))))
        check("resume reattaches", resumed.state.sandbox_id == session.state.sandbox_id)

        inner = session._inner
        first = await inner.pty_exec_start("python3 -c 'name = input(\"name? \"); print(\"hello\", name)'", shell=True, tty=True, yield_time_s=5)
        check("terminal command waits for input", first.process_id is not None and b"name?" in first.output, first.output)
        done = first
        if first.process_id is not None:
            done = await inner.pty_write_stdin(session_id=first.process_id, chars="ada\n", yield_time_s=10)
        check("terminal input reaches the command, which ends", b"hello ada" in done.output and done.exit_code == 0, (done.output, done.exit_code))
        bg = await inner.pty_exec_start("echo bg; exit 4", shell=True, yield_time_s=10)
        check("background command reports its exit", bg.exit_code == 4 and b"bg" in bg.output, (bg.output, bg.exit_code))
        snap = await inner.persist_snapshot()
        check("persist_snapshot answers an id", bool(snap), snap)

        await session.exec(f"nohup python3 -m http.server {PORT} >/dev/null 2>&1 &", shell=True)
        await session.exec(f"for i in $(seq 50); do python3 -c 'import urllib.request; urllib.request.urlopen(\"http://localhost:{PORT}\")' 2>/dev/null && exit 0; sleep 0.2; done; exit 1", shell=True)
        try:
            endpoint = await session.resolve_exposed_port(PORT)
        except ExposedPortUnavailableError as err:
            print(f"skip private preview port: {err}", flush=True)
        else:
            url = endpoint.url_for("http")
            bare = url.split("?")[0]
            # A browser opens the URL: the gateway swaps the query token for a cookie with a redirect.
            check("private preview URL in a browser", await asyncio.to_thread(fetch, url, cookies=True) == 200, endpoint.host)
            token = endpoint.query.removeprefix("gregale_preview_token=")
            bearer = {"Authorization": f"Bearer {token}"}
            check("private preview port with its token as bearer", await asyncio.to_thread(fetch, bare, bearer) == 200, endpoint.host)
            check("private preview port refuses without it", await asyncio.to_thread(fetch, bare) >= 400, bare)
    finally:
        await session.aclose()
    print("PASS openai-agents-gregale")


def fetch(url: str, headers: dict[str, str] | None = None, *, cookies: bool = False) -> int:
    handlers = [urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar())] if cookies else []
    try:
        with urllib.request.build_opener(*handlers).open(urllib.request.Request(url, headers=headers or {}), timeout=30) as res:
            return res.status
    except urllib.error.HTTPError as err:
        return err.code


if __name__ == "__main__":
    asyncio.run(main())
    sys.exit(0)
