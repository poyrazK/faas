"""Live smoke test: the Deep Agents backend against a real Gregale.

Run by `make sandbox-adapters-smoke` (and the TestSandboxAdapters journey)
with GREGALE_API_KEY, GREGALE_API_BASE and, optionally, GREGALE_SMOKE_LABEL
(a label the journey sweeper finds leftovers by). It opens one session,
drives Deep Agents' primitives and file tools through the backend, and
closes the session whatever happens. It prints one line per check.
"""

import os
import sys

from gregale_sandbox_e2b import Sandbox
from langchain_gregale import GregaleSandbox


def check(name: str, ok: bool, detail: object = "") -> None:
    print(f"{'ok  ' if ok else 'FAIL'} {name}{'' if ok else f': {detail!r}'}", flush=True)
    if not ok:
        raise SystemExit(1)


def main() -> None:
    label = os.environ.get("GREGALE_SMOKE_LABEL")
    sbx = Sandbox.create("codex", metadata={"e2ej": label} if label else None)
    try:
        b = GregaleSandbox(sandbox=sbx)
        r = b.execute("echo hello; id -u")
        check("execute", r.exit_code == 0 and r.output.startswith("hello"), r)
        r = b.execute("echo oops >&2; exit 3")
        check("non-zero exit is a result", r.exit_code == 3 and "<stderr>oops</stderr>" in r.output, r)
        path = "/workspace/smoke/app.py"
        check("write", b.write(path, "print('hi')\n").error is None)
        e = b.edit(path, "hi", "gregale")
        check("edit", e.error is None and e.occurrences == 1, e)
        rd = b.read(path)
        check("read", rd.error is None and "gregale" in str(rd.file_data["content"]), rd)
        g = b.grep("gregale", "/workspace/smoke")
        check("grep", g.error is None and [m["path"] for m in g.matches] == [path], g)
        gl = b.glob("*.py", "/workspace/smoke")
        check("glob", gl.error is None and len(gl.matches) == 1, gl)
        r = b.execute(f"python3 {path}")
        check("run what was written", r.exit_code == 0 and r.output.strip() == "gregale", r)
        down = b.download_files([path, "/workspace/smoke/missing.txt"])
        check("download", down[0].content == b"print('gregale')\n" and down[1].error == "file_not_found", down)
        up = b.upload_files([("/tmp/smoke-outside.txt", b"outside")])
        check("upload outside /workspace", up[0].error is None and b.execute("cat /tmp/smoke-outside.txt").output == "outside", up)
    finally:
        sbx.kill()
    print("PASS langchain-gregale")


if __name__ == "__main__":
    main()
    sys.exit(0)
