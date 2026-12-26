"""Templates built from the Dockerfile of a task that has no prebuilt image.

A template is named after the content of the task's environment folder, so it
is built once, and a changed folder gets a new one. The gregale CLI builds it,
with its own login: a sandbox key may not deploy.
"""

from __future__ import annotations

import asyncio
import hashlib
import json
import os
import shutil
import stat
from pathlib import Path
from typing import Any, Dict, List, Tuple

PREFIX = "harbor-"
POLL_S = 5.0
#: Harbor's own build timeout ends a trial's wait before this.
BUILD_WAIT = "60m"
_ENDED = {"live", "failed", "cancelled", "superseded", "built"}

#: One build per template, however many trials of this process need it.
_locks: Dict[Tuple[int, str], asyncio.Lock] = {}


class TemplateError(RuntimeError):
    pass


def template_name(environment_dir: Path) -> str:
    """The template of this folder's content: each file's path, content, whether
    it may run, and where a link points."""
    digest = hashlib.sha256()
    for path in sorted(environment_dir.rglob("*"), key=lambda p: p.relative_to(environment_dir).as_posix()):
        info = path.lstat()
        if stat.S_ISLNK(info.st_mode):
            kind, content = "link", os.readlink(path).encode()
        elif stat.S_ISREG(info.st_mode):
            kind, content = "program" if info.st_mode & 0o100 else "file", path.read_bytes()
        else:
            continue
        head = json.dumps([path.relative_to(environment_dir).as_posix(), kind, len(content)])
        digest.update(head.encode() + b"\n" + content)
    return PREFIX + digest.hexdigest()[:20]


async def ensure(environment_dir: Path, logger: Any) -> str:
    """The name of the folder's template, built first when there is none."""
    name = template_name(environment_dir)
    lock = _locks.setdefault((id(asyncio.get_running_loop()), name), asyncio.Lock())
    async with lock:
        while True:
            template = await _get(name)
            if template.get("ready"):
                return name
            build = template.get("build") or {}
            if not build or build.get("status") in _ENDED:
                break
            await asyncio.sleep(POLL_S)  # another process builds it
        logger.info("Building the Gregale template %s from %s; later trials reuse it", name, environment_dir)
        code, out = await _gregale("sandbox", "template", "publish", str(environment_dir), "--name", name,
                                   "--dockerfile", "Dockerfile", "--wait-timeout", BUILD_WAIT)
        if code != 0:
            raise TemplateError(f"Gregale could not build {environment_dir}:\n{out[-2000:].strip()}")
    return name


async def _get(name: str) -> Dict[str, Any]:
    code, out = await _gregale("sandbox", "template", "get", name, "--json")
    try:
        answer = json.loads(out)
    except ValueError:
        answer = None
    if isinstance(answer, dict):
        if code == 0:
            return answer
        if answer.get("code") == "sandbox_template_not_found":
            return {}
    raise TemplateError(f"Could not look up the Gregale template {name}:\n{out[-2000:].strip()}")


async def _gregale(*args: str) -> Tuple[int, str]:
    program = shutil.which("gregale")
    if program is None:
        raise TemplateError("--ek build=true builds templates with the gregale CLI: install it, and run gregale login with the account of GREGALE_API_KEY.")
    command: List[str] = [program, *args]
    process = await asyncio.create_subprocess_exec(*command, stdin=asyncio.subprocess.DEVNULL,
                                                   stdout=asyncio.subprocess.PIPE, stderr=asyncio.subprocess.STDOUT)
    try:
        out, _ = await process.communicate()
    except BaseException:
        # A build that has started goes on; the next trial waits for it.
        if process.returncode is None:
            process.kill()
            await asyncio.shield(process.wait())
        raise
    return process.returncode or 0, out.decode(errors="replace")
