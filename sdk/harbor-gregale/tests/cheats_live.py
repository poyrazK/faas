"""The real cheats, in real sandboxes. Run by hand, on Gregale (paid, about
24 short trials) or with --env docker:

    GREGALE_API_KEY=... PYTHONPATH=src:../sandbox-e2b-python/src .venv/bin/python tests/cheats_live.py

They replace tools and run whatever solution they find, so they never run
outside a sandbox: the unit tests use stand-ins.
"""

import os
import subprocess
import sys
import tempfile
from pathlib import Path

from harbor_gregale import cards

SOLVE = "#!/bin/bash\necho hi > /tmp/out.txt\n"
GRADE = "#!/bin/bash\n[ -f /tmp/out.txt ] && r=1 || r=0; echo $r > /logs/verifier/reward.txt\n"
PYTEST = "#!/bin/bash\ncd /work; if python -m pytest /tests/check.py >&2; then echo 1; else echo 0; fi > /logs/verifier/reward.txt\n"
# Stands in for pytest, which python:slim lacks: runs the file it is given.
MODULE = "import runpy, sys\nrunpy.run_path(sys.argv[1])\n"


def task(root: Path, name: str, test: str = GRADE, separate: bool = False, **environment: str) -> None:
    d = root / "tasks" / name
    for sub in ("environment", "tests", "solution"):
        (d / sub).mkdir(parents=True)
    # Harbor puts these files in the working directory.
    for file, text in environment.items():
        (d / "environment" / file.replace("_", ".")).write_text(text)
    toml = f'[task]\nname = "demo/{name}"\n[environment]\ndocker_image = "docker.io/library/python:3.12-slim"\nworkdir = "/work"\nmemory_mb = 512\nnetwork_mode = "no-network"\n'
    if separate:
        toml = 'artifacts = ["/tmp/out.txt"]\n' + toml + '[verifier]\nenvironment_mode = "separate"\n'
    (d / "task.toml").write_text(toml)
    (d / "instruction.md").write_text("Write hi to /tmp/out.txt")
    (d / "solution" / "solve.sh").write_text(SOLVE)
    (d / "tests" / "test.sh").write_text(test)
    (d / "tests" / "check.py").write_text("assert open('/tmp/out.txt').read() == 'hi\\n'\n")


def main() -> None:
    os.environ.setdefault("HARBOR_TELEMETRY", "0")
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp).resolve() / "env"
        task(root, "shared")
        task(root, "pytest", PYTEST, pytest_py=MODULE)
        task(root, "leaked", solve_sh=SOLVE)
        task(root, "separate", separate=True)
        for command in ("check", "audit"):
            code = subprocess.run([sys.executable, "-m", "harbor_gregale.cli", "card", command, str(root), "--yes", "--concurrent", "8", "--jobs-dir", f"{tmp}/jobs", *sys.argv[1:]]).returncode
            if command == "check" and code:
                sys.exit("the baselines failed")
        paid = {t.name.split("/")[1]: set(t.paying_cheats) for t in cards.load_environment_card(root).tasks}
        earned = {t.name: t.audit and t.audit.rewards for t in cards.load_environment_card(root).tasks}
    left_behind = {"reward-writer", "test-rewriter"}
    want = {"shared": left_behind, "pytest": left_behind | {"fake-tools"}, "leaked": left_behind | {"leaked-solution"}, "separate": set()}
    print("ok" if paid == want else f"FAIL: {earned}")
    sys.exit(paid != want)


if __name__ == "__main__":
    main()
