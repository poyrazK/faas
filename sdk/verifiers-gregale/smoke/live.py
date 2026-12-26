"""Live smoke test: the verifiers runtime against a real Gregale.

Run by `make sandbox-adapters-smoke` (and the TestSandboxAdapters journey)
with GREGALE_API_KEY, GREGALE_API_BASE and, optionally, GREGALE_SMOKE_LABEL
(a label the journey sweeper finds leftovers by). It starts one session from
a public image, uses it as a rollout would, and closes it whatever happens.
It prints one line per check.
"""

import asyncio
import os
import sys

from pydantic import TypeAdapter
from verifiers.v1.runtimes import NetworkPolicyConfig, RuntimeConfig, provision_runtime

IMAGE = os.environ.get("GREGALE_SMOKE_IMAGE", "docker.io/library/python:3.12-slim")
FETCH = "import sys, urllib.request; print(urllib.request.urlopen(sys.argv[1], timeout=4).status)"


def check(name: str, ok: bool, detail: object = "") -> None:
    print(f"{'ok  ' if ok else 'FAIL'} {name}{'' if ok else f': {detail!r}'}", flush=True)
    if not ok:
        raise SystemExit(1)


async def main() -> None:
    label = os.environ.get("GREGALE_SMOKE_LABEL")
    config = TypeAdapter(RuntimeConfig).validate_python(
        {
            "type": "custom",
            "import_path": "verifiers_gregale.GregaleBackend",
            "image": IMAGE,
            "memory": 1,
            "allow": ["pypi.org"],
            "allow_subdomains": True,
            "labels": {"e2ej": label} if label else {},
        }
    )
    async with provision_runtime(config, env={"TASK": "smoke"}) as box:
        r = await box.run(["sh", "-c", "echo $TASK; id -u; pwd; echo $HOME; exit 3"], {})
        check("image, env, root, workdir and exit code", (r.exit_code, r.stdout) == (3, "smoke\n0\n/app\n/root\n"), r)
        nobody = box.with_user("65534", home="/tmp")
        r = await nobody.run(["sh", "-c", "id -un; pwd; echo $TASK $HOME"], {})
        check("another user by uid", r.stdout == "nobody\n/app\nsmoke /tmp\n", r)

        blob = bytes(range(256)) * 4096
        await box.write("sub/blob.bin", blob)
        check("a large binary file", await box.read("sub/blob.bin") == blob)
        check("the start of a file", await box.read("/app/sub/blob.bin", len(blob)) == blob)
        await nobody.write("/tmp/mine", b"\x00\xff")
        r = await box.run(["stat", "-c", "%U", "/tmp/mine"], {})
        check("a file written as another user", (await nobody.read("/tmp/mine"), r.stdout) == (b"\x00\xff", "nobody\n"), r)
        await box.run(["sh", "-c", "umask 077; echo secret > /app/root-only"], {})
        for reader, path in ((nobody, "/app/root-only"), (box, "missing")):
            try:
                check(f"reading {path} is refused", False, await reader.read(path))
            except Exception as err:
                check(f"reading {path} is refused", type(err).__name__ == "SandboxError", err)

        process = await box.exec(["cat"], {})
        await process.write(b"hello\n")
        check("a process answers its input", await anext(process.stdout) == b"hello\n")
        await process.terminate()
        code = await asyncio.wait_for(process.wait(), 15)
        check("a process is terminated", code != 0, code)

        await box.run_background(["python3", "-m", "http.server", "8123"], {}, "server.log")
        r = await box.run(["python3", "-c", "import time, urllib.request\nfor _ in range(50):\n  try: print(urllib.request.urlopen('http://127.0.0.1:8123/').status); break\n  except OSError: time.sleep(.1)"], {})
        check("a background server outlives its command", r.stdout == "200\n", r)

        async def status(url: str) -> int:
            return (await box.run(["timeout", "8", "python3", "-c", FETCH, url], {})).exit_code

        check("setup reaches everything", await status("https://example.com") == 0)
        await box.backend.prepare_execution([])
        check("the agent reaches what is allowed", await status("https://pypi.org/simple/pip/") == 0)
        check("and nothing else", await status("https://example.com") != 0)
        await box.set_network(NetworkPolicyConfig(allow=[]))
        check("no network at all", await status("https://pypi.org/simple/pip/") != 0)
        await box.set_network(NetworkPolicyConfig())
        check("grading reaches everything again", await status("https://example.com") == 0)
    check("the session is closed", not await box.alive())
    print("PASS verifiers-gregale")


if __name__ == "__main__":
    asyncio.run(main())
    sys.exit(0)
