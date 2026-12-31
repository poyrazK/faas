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
        published = False
        # Harbor's build timeout ends this. It waits for the template and not
        # for a build: another process may publish the same one, and Gregale
        # then shows only the newer build.
        while True:
            template = await _get(name)
            if template.get("ready"):
                return name
            build = template.get("build") or {}
            status = build.get("status")
            if build and status not in _ENDED or published and status == "live":
                await asyncio.sleep(POLL_S)
            elif published:
                raise TemplateError(f"Gregale could not build {environment_dir}: the build ended as {status or 'unknown'}. "
                                    f"{build.get('error') or ''}\nSee: gregale deployment get {build.get('id')}")
            else:
                await _publish(environment_dir, name, logger)
                published = True


async def _publish(environment_dir: Path, name: str, logger: Any) -> None:
    logger.info("Building the Gregale template %s from %s; later trials reuse it", name, environment_dir)
    code, _, err = await _gregale("sandbox", "template", "publish", str(environment_dir), "--name", name,
                                  "--dockerfile", "Dockerfile", "--no-wait", "--json")
    if code != 0:
        template = await _get(name)
        status = (template.get("build") or {}).get("status")
        if template.get("ready") or status and status not in _ENDED:
            return  # another process was first
        raise TemplateError(f"Gregale could not build {environment_dir}:\n{err[-2000:].strip()}")
    if err.strip():
        # With --json, stderr holds only warnings: folders the CLI leaves out
        # and secrets it masks, which Docker would have sent.
        logger.warning("The template %s may differ from a Docker build of %s:\n%s", name, environment_dir, err[-2000:].strip())


async def _get(name: str) -> Dict[str, Any]:
    code, out, err = await _gregale("sandbox", "template", "get", name, "--json")
    try:
        answer = json.loads(out if code == 0 else err)
    except ValueError:
        answer = None
    if isinstance(answer, dict):
        if code == 0:
            return answer
        if answer.get("code") == "sandbox_template_not_found":
            return {}
    raise TemplateError(f"Could not look up the Gregale template {name}:\n{(err or out)[-2000:].strip()}")


async def _gregale(*args: str) -> Tuple[int, str, str]:
    """The command's exit code, output and error output."""
    program = shutil.which("gregale")
    if program is None:
        raise TemplateError("--ek build=true builds templates with the gregale CLI: install it, and run gregale login with the account of GREGALE_API_KEY.")
    command: List[str] = [program, *args]
    process = await asyncio.create_subprocess_exec(*command, stdin=asyncio.subprocess.DEVNULL,
                                                   stdout=asyncio.subprocess.PIPE, stderr=asyncio.subprocess.PIPE)
    try:
        out, err = await process.communicate()
    except BaseException:
        # A build that has started goes on; the next trial waits for it.
        if process.returncode is None:
            process.kill()
            await asyncio.shield(process.wait())
        raise
    return process.returncode or 0, out.decode(errors="replace"), err.decode(errors="replace")
