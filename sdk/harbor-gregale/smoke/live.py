"""Live smoke test: the Harbor environment against a real Gregale.

Run by `make sandbox-adapters-smoke` (and the TestSandboxAdapters journey)
with GREGALE_API_KEY, GREGALE_API_BASE and, optionally, GREGALE_SMOKE_LABEL
(a label the journey sweeper finds leftovers by). It starts one session from
a public image, as Harbor would for a task, runs commands, moves files, and
closes the session whatever happens. It prints one line per check.
"""

import asyncio
import os
import sys
import tempfile
from pathlib import Path

from harbor.models.task.config import EnvironmentConfig, NetworkMode, NetworkPolicy
from harbor.models.trial.paths import TrialPaths
from harbor_gregale import GregaleEnvironment

IMAGE = os.environ.get("GREGALE_SMOKE_IMAGE", "docker.io/library/python:3.12-slim")


def check(name: str, ok: bool, detail: object = "") -> None:
    print(f"{'ok  ' if ok else 'FAIL'} {name}{'' if ok else f': {detail!r}'}", flush=True)
    if not ok:
        raise SystemExit(1)


async def main() -> None:
    label = os.environ.get("GREGALE_SMOKE_LABEL")
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        (root / "environment").mkdir()
        (root / "environment" / "seed.txt").write_text("seed\n")
        env = GregaleEnvironment(
            environment_dir=root / "environment",
            environment_name="smoke",
            session_id="smoke__env",
            trial_paths=TrialPaths(trial_dir=root / "trial"),
            task_env_config=EnvironmentConfig(docker_image=IMAGE, workdir="/app", memory_mb=512, env={"TASK": "smoke"}),
            network_policy=NetworkPolicy(network_mode=NetworkMode.ALLOWLIST, allowed_hosts=["pypi.org"]),
            allow_subdomains=True,
            **({"labels": {"e2ej": label}} if label else {}),
        )
        await env.start(force_build=False)
        try:
            r = await env.exec("cat seed.txt; echo $TASK; id -u; pwd")
            check("image, workdir, env and root", r.stdout == "seed\nsmoke\n0\n/app\n", r)
            r = await env.exec("id -un; echo $TASK", user=65534)
            check("another user by uid", r.stdout == "nobody\nsmoke\n", r)
            r = await env.exec("exit 3")
            check("non-zero exit is a result", r.return_code == 3, r)
            r = await env.exec("echo before; sleep 30", timeout_sec=2)
            check("timeout is 124", r.return_code == 124 and r.stdout == "before\n", r)
            for user in (None, 65534):
                tick = asyncio.create_task(env.exec("(while :; do date +%s%N >> /tmp/tick; sleep 0.2; done) & wait", user=user))
                await asyncio.wait({tick}, timeout=3)
                tick.cancel()
                await asyncio.wait({tick})
                # Appended to, never truncated: a kill cannot leave it empty.
                r = await env.exec("a=$(cat /tmp/tick); sleep 1; b=$(cat /tmp/tick); rm -f /tmp/tick; echo \"${#a} ${#b}\"; [ -n \"$a\" ] && [ \"$a\" = \"$b\" ]")
                check(f"a cancelled command leaves nothing running, user {user or 'root'}", tick.cancelled() and r.return_code == 0, r)
            script = root / "run.sh"
            script.write_text("#!/bin/sh\necho ran\n")
            script.chmod(0o755)
            await env.upload_file(script, "/opt/tools/run.sh")
            r = await env.exec("/opt/tools/run.sh > /app/out.txt")
            check("upload keeps the mode", r.return_code == 0, r)
            await env.download_dir("/app", root / "down")
            check("download", (root / "down" / "out.txt").read_text() == "ran\n")
            get = "import urllib.request,sys; urllib.request.urlopen(sys.argv[1], timeout=20)"
            r = await env.exec(f"python3 -c '{get}' https://pypi.org/simple/pip/")
            check("allowed host answers", r.return_code == 0, r)
            r = await env.exec(f"python3 -c '{get}' https://example.com/")
            check("other hosts do not", r.return_code != 0, r)
        finally:
            await env.stop(delete=True)
    print("PASS harbor-gregale")


if __name__ == "__main__":
    asyncio.run(main())
    sys.exit(0)
