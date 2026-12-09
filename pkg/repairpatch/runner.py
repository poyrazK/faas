"""Run by the sandbox gateway as root. Repository code runs under fresh UIDs."""

import ast
import base64
import ctypes
import hashlib
import http.client
import json
import os
from pathlib import Path, PurePosixPath
import shutil
import signal
import socket
import subprocess
import sys
import tarfile
import tempfile
import time

WORKSPACE = Path("/workspace")
GIT_ENV = {
    "PATH": "/usr/bin:/bin",
    "GIT_CONFIG_GLOBAL": "/dev/null",
    "GIT_CONFIG_NOSYSTEM": "1",
    "HOME": "/nonexistent",
}
MAX_ARCHIVE_CONTENT = 64 << 20
MAX_PUBLICATION_CONTENT = 256 << 10
MAX_PUBLICATION_FILES = 32
MAX_PATCH_BYTES = 64 << 10
MAX_PROPOSAL_SOURCE_BYTES = 128 << 10


class CheckFailed(Exception):
    pass


def unpack(archive, target):
    root_name = None
    seen = set()
    total = 0
    with tarfile.open(archive, "r:gz") as source:
        for member in source:
            parts = PurePosixPath(member.name).parts
            if not parts or any(p.lower() in ("/", "..", ".git") for p in parts):
                raise CheckFailed("unsupported_source_tree")
            if root_name is None:
                root_name = parts[0]
            if parts[0] != root_name:
                raise CheckFailed("unsupported_source_tree")
            if len(parts) == 1:
                if not member.isdir():
                    raise CheckFailed("unsupported_source_tree")
                continue
            rel = parts[1:]
            if rel in seen or len(seen) >= 4096:
                raise CheckFailed("unsupported_source_tree")
            seen.add(rel)
            path = target.joinpath(*rel)
            if member.isdir():
                path.mkdir(parents=True, exist_ok=True)
                continue
            if not member.isfile() or member.size < 0:
                raise CheckFailed("unsupported_source_tree")
            total += member.size
            if total > MAX_ARCHIVE_CONTENT:
                raise CheckFailed("source_too_large")
            path.parent.mkdir(parents=True, exist_ok=True)
            with source.extractfile(member) as src, path.open("xb") as out:
                shutil.copyfileobj(src, out)
            path.chmod(0o755 if member.mode & 0o111 else 0o644)


def git_bytes(root, *args):
    result = subprocess.run(
        ["git", "-c", "core.hooksPath=/dev/null", "-c", "core.autocrlf=false",
         "-c", "core.filemode=true", *args],
        cwd=root, env=GIT_ENV, check=False, capture_output=True, timeout=15,
    )
    if result.returncode:
        raise CheckFailed("patch_does_not_apply" if args[0] == "apply" else "unsupported_source_tree")
    return result.stdout


def git(root, *args):
    return git_bytes(root, *args).decode("ascii").strip()


def preflight(root, archive, expected_tree):
    root.mkdir(mode=0o755)
    unpack(archive, root)
    git(root, "init", "--quiet", "--template=")
    (root / ".git").chmod(0o700)
    git(root, "add", "-f", "--", ".")
    if git(root, "write-tree") != expected_tree:
        raise CheckFailed("source_tree_mismatch")


def unprivileged():
    if ctypes.CDLL(None, use_errno=True).prctl(38, 1, 0, 0, 0) != 0:
        raise OSError(ctypes.get_errno(), "could not disable privilege elevation")


def stop_user(uid):
    # A child can leave the Uvicorn process group. Retire this workload's
    # whole UID before probing the other tree in the same sandbox.
    for _ in range(6):
        running = False
        for process in Path("/proc").iterdir():
            if not process.name.isdecimal():
                continue
            try:
                fd = os.pidfd_open(int(process.name))
            except ProcessLookupError:
                continue
            try:
                status = (process / "status").read_text()
                fields = {line.split(":", 1)[0]: line.split(":", 1)[1].split()
                          for line in status.splitlines() if ":" in line}
                if str(uid) not in fields.get("Uid", ()) or fields.get("State", ["Z"])[0] == "Z":
                    continue
                running = True
                signal.pidfd_send_signal(fd, signal.SIGKILL)
            except (FileNotFoundError, ProcessLookupError):
                pass
            finally:
                os.close(fd)
        if not running:
            return
        time.sleep(0.05)
    raise CheckFailed("sandbox_execution_failed")


def check_http(root, project, path, fixture, uid, temp):
    try:
        return run_fastapi(root, project, path, fixture, uid, temp)
    finally:
        stop_user(uid)


def run_fastapi(root, project, path, fixture, uid, temp):
    workdir = root.joinpath(*PurePosixPath(project).parts) if project else root
    if workdir != root and root not in workdir.resolve().parents:
        raise CheckFailed("unsupported_source_tree")
    entry = next((name for name in ("main", "app") if (workdir / (name + ".py")).is_file()), None)
    requirements = workdir / "requirements.txt"
    if entry is None or not requirements.is_file():
        raise CheckFailed("unsupported_fastapi_layout")
    home = temp / f"runtime-{uid}"
    home.mkdir(mode=0o700)
    os.chown(home, uid, uid)
    env = {
        "PATH": "/usr/local/bin:/usr/bin:/bin",
        "HOME": str(home),
        "PYTHONDONTWRITEBYTECODE": "1",
        "GREGALE_API_SANDBOX": "1",
        "GREGALE_API_SANDBOX_SEED": json.dumps(fixture, separators=(",", ":")),
        "PIP_CONFIG_FILE": "/dev/null",
    }
    child = dict(cwd=workdir, env=env, user=uid, group=uid, extra_groups=[],
                 preexec_fn=unprivileged, stdin=subprocess.DEVNULL,
                 stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
                 start_new_session=True)
    venv = home / "venv"
    steps = [[sys.executable, "-m", "venv", str(venv)],
             [str(venv / "bin/python"), "-m", "pip", "--disable-pip-version-check",
              "install", "--no-input", "--timeout", "8", "--retries", "1", "-r", str(requirements)]]
    for step in steps:
        try:
            with subprocess.Popen(step, **child) as process:
                try:
                    code = process.wait(timeout=65)
                finally:
                    stop(process)
            if code:
                raise CheckFailed("dependency_install_failed")
        except subprocess.TimeoutExpired as error:
            raise CheckFailed("dependency_install_failed") from error
    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        port = listener.getsockname()[1]
    args = [str(venv / "bin/python"), "-m", "uvicorn", entry + ":app",
            "--host", "127.0.0.1", "--port", str(port)]
    with subprocess.Popen(args, **child) as process:
        try:
            deadline = time.monotonic() + 12
            while process.poll() is None and time.monotonic() < deadline:
                try:
                    with socket.create_connection(("127.0.0.1", port), timeout=0.3):
                        break
                except OSError:
                    time.sleep(0.1)
            else:
                raise CheckFailed("fastapi_start_failed")
            connection = http.client.HTTPConnection("127.0.0.1", port, timeout=4)
            try:
                connection.request("GET", path)
                return connection.getresponse().status
            except (OSError, http.client.HTTPException) as error:
                raise CheckFailed("request_unavailable") from error
            finally:
                connection.close()
        finally:
            stop(process)


def stop(process):
    try:
        os.killpg(process.pid, signal.SIGKILL)
    except ProcessLookupError:
        pass


def publication(root, base_tree):
    diff_args = ("--cached", "-z", "--no-renames", base_tree, "--")
    raw = git_bytes(root, "diff", "--raw", "--no-abbrev", *diff_args).split(b"\0")[:-1]
    if not raw or len(raw) // 2 > MAX_PUBLICATION_FILES:
        return None
    stats = {}
    for line in git_bytes(root, "diff", "--numstat", *diff_args).split(b"\0")[:-1]:
        added, removed, path = line.split(b"\t", 2)
        stats[path] = (int(added) if added != b"-" else 0, int(removed) if removed != b"-" else 0)
    changes = []
    size = 0
    for record, path_bytes in zip(raw[::2], raw[1::2]):
        try:
            path = path_bytes.decode("utf-8")
        except UnicodeDecodeError:
            return None
        if (len(path_bytes) > 1024 or "\\" in path or
                any(ord(c) < 32 or 127 <= ord(c) <= 159 for c in path) or
                any(p.lower() in ("", ".", "..", ".git") for p in path.split("/"))):
            return None
        old_mode, mode, _, blob, status = record[1:].split()
        if status not in (b"A", b"M", b"D") or mode not in (b"100644", b"100755", b"000000"):
            return None
        added, removed = stats[path_bytes]
        change = {"path": path, "mode": (old_mode if status == b"D" else mode).decode("ascii"),
                  "additions": added, "deletions": removed}
        if status != b"D":
            blob = blob.decode("ascii")
            size += int(git(root, "cat-file", "-s", blob))
            if size > MAX_PUBLICATION_CONTENT:
                return None
            change["content"] = base64.b64encode(git_bytes(root, "cat-file", "blob", blob)).decode("ascii")
        changes.append(change)
    return json.dumps(changes, ensure_ascii=False, separators=(",", ":")).encode("utf-8")


def handler_source(workdir, route):
    entry = next((name for name in ("main.py", "app.py") if (workdir / name).is_file()), None)
    if entry is None:
        raise CheckFailed("proposal_unavailable")
    with (workdir / entry).open("rb") as source:
        raw = source.read(MAX_PROPOSAL_SOURCE_BYTES + 1)
    if len(raw) > MAX_PROPOSAL_SOURCE_BYTES:
        raise CheckFailed("proposal_unavailable")
    try:
        module = ast.parse(raw.decode("utf-8"))
    except (SyntaxError, UnicodeError, RecursionError):
        raise CheckFailed("proposal_unavailable") from None
    lines = raw.splitlines(keepends=True)
    matches = []
    for node in module.body:
        if not isinstance(node, (ast.FunctionDef, ast.AsyncFunctionDef)):
            continue
        for decorator in node.decorator_list:
            if (isinstance(decorator, ast.Call) and isinstance(decorator.func, ast.Attribute)
                    and isinstance(decorator.func.value, ast.Name) and decorator.func.value.id == "app"
                    and decorator.func.attr == "get" and decorator.args
                    and isinstance(decorator.args[0], ast.Constant) and decorator.args[0].value == route):
                matches.append(node)
    if len(matches) != 1 or len(matches[0].decorator_list) != 1:
        raise CheckFailed("proposal_unavailable")
    handler = matches[0]
    start, end = handler.decorator_list[0].lineno - 1, handler.end_lineno
    signature = (type(handler), handler.name, ast.dump(handler.args),
                 ast.dump(handler.returns) if handler.returns else None,
                 ast.dump(handler.decorator_list[0]))
    return entry, signature, lines, start, end


def propose_patch(baseline, candidate, passing, spec):
    root = spec["source_root"]
    route = spec["path"]
    if not route.isascii() or "%" in route or "{" in route or "}" in route:
        raise CheckFailed("proposal_unavailable")
    failed = handler_source(baseline / root, route)
    current = handler_source(candidate / root, route)
    good = handler_source(passing / root, route)
    if failed[:2] != current[:2] or failed[2][failed[3]:failed[4]] != current[2][current[3]:current[4]]:
        raise CheckFailed("proposal_base_handler_changed")
    if current[:2] != good[:2]:
        raise CheckFailed("proposal_unavailable")
    name, _, lines, start, end = current
    restored = good[2][good[3]:good[4]]
    if lines[start:end] == restored:
        raise CheckFailed("proposal_unavailable")
    updated = b"".join(lines[:start]) + b"".join(restored)
    if lines[end:] and not updated.endswith((b"\n", b"\r")):
        updated += b"\n"
    path = candidate / root / name
    path.write_bytes(updated + b"".join(lines[end:]))
    git(candidate, "add", "--", str(path.relative_to(candidate)))
    patch = git_bytes(candidate, "diff", "--cached", "--binary", "--no-ext-diff", "--no-textconv", spec["base_tree"], "--")
    if len(patch) > MAX_PATCH_BYTES or not patch.startswith(b"diff --git "):
        raise CheckFailed("proposal_unavailable")
    return patch


def write_artifact(name, data):
    # Refuse to follow a path that checked code placed in the workspace.
    with (WORKSPACE / name).open("xb") as output:
        output.write(data)
    return hashlib.sha256(data).hexdigest()


def validate(spec):
    result = {}
    try:
        with tempfile.TemporaryDirectory(prefix="gregale-repair-") as directory:
            temp = Path(directory)
            temp.chmod(0o711)
            baseline = temp / "baseline"
            candidate = temp / "candidate"
            failed_archive = WORKSPACE / "failed.tar.gz"
            base_archive = failed_archive if spec["same_base"] else WORKSPACE / "base.tar.gz"
            preflight(baseline, failed_archive, spec["failed_tree"])
            preflight(candidate, base_archive, spec["base_tree"])
            proposal = None
            if spec.get("passing_tree"):
                passing = temp / "passing"
                preflight(passing, WORKSPACE / "passing.tar.gz", spec["passing_tree"])
                proposal = propose_patch(baseline, candidate, passing, spec)
            else:
                patch = temp / "fix.diff"
                payload = (WORKSPACE / "fix.diff").read_bytes()
                if hashlib.sha256(payload).hexdigest() != spec["patch_sha256"]:
                    raise CheckFailed("patch_digest_mismatch")
                patch.write_bytes(payload if payload.endswith(b"\n") else payload + b"\n")
                patch.chmod(0o600)
                git(candidate, "apply", "--index", "--", str(patch))
            if any(f.is_symlink() for f in candidate.rglob("*")):
                raise CheckFailed("unsupported_source_tree")
            tested_tree = git(candidate, "write-tree")
            if tested_tree == spec["base_tree"]:
                raise CheckFailed("empty_patch")
            changes = publication(candidate, spec["base_tree"])
            result["baseline_http_status"] = check_http(baseline, spec["source_root"], spec["path"], spec["fixture"], 20101, temp)
            if result["baseline_http_status"] != spec["expected_http"]:
                raise CheckFailed("baseline_did_not_reproduce")
            result["fixed_http_status"] = check_http(candidate, spec["source_root"], spec["path"], spec["fixture"], 20102, temp)
            if not 200 <= result["fixed_http_status"] < 300:
                raise CheckFailed("patch_check_failed")
            if proposal is not None:
                if changes is None:
                    raise CheckFailed("proposal_unavailable")
                result["generated_patch_sha256"] = write_artifact("proposal.diff", proposal)
            if changes is not None:
                result["publication_sha256"] = write_artifact("publication.json", changes)
            result["tested_source_tree"] = tested_tree
    except CheckFailed as error:
        result["failure_code"] = str(error)
    except (OSError, ValueError, RuntimeError, tarfile.TarError, subprocess.TimeoutExpired):
        result["failure_code"] = "sandbox_execution_failed"
    return result


if __name__ == "__main__":
    print(json.dumps(validate(json.loads(sys.argv[1])), separators=(",", ":")))
