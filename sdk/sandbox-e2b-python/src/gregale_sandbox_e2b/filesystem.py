"""sandbox.files: the session's files, anywhere in the sandbox.

A relative path is relative to /workspace. Outside it a call has the
permissions of its user: the session's user, or root. A session started
before the files API reached outside /workspace (ADR-20270101094500) is
served by commands there, without list and get_info and up to
OUTSIDE_MAX_BYTES a file.
"""

from __future__ import annotations

import base64
import io
import json
import os
import posixpath
import socket
import threading
from dataclasses import dataclass
from datetime import datetime, timezone
from enum import Enum
from typing import IO, Any, Callable, Dict, Iterator, List, Optional, Tuple, Union

from .api import problem_code
from .connection import Connection
from .errors import InvalidArgumentException, NotFoundException, SandboxException, UnsupportedException

WORKSPACE = "/workspace"

#: The largest file outside /workspace that a session from before
#: ADR-20270101094500 reads or writes.
OUTSIDE_MAX_BYTES = 256 << 10

WriteData = Union[str, bytes, bytearray, IO[Any]]


class FileType(str, Enum):
    FILE = "file"
    DIR = "dir"
    SYMLINK = "symlink"


@dataclass
class WriteInfo:
    name: str
    path: str
    type: Optional[FileType] = None


@dataclass
class WriteEntry:
    path: str
    data: WriteData


@dataclass
class EntryInfo:
    name: str
    type: Optional[FileType]
    path: str
    size: int
    mode: int
    permissions: str
    owner: str
    group: str
    modified_time: Optional[datetime] = None
    symlink_target: Optional[str] = None


def workspace_relative(p: str) -> Optional[str]:
    """The workspace-relative form of p, or None when p is outside it."""
    rel = p
    if p.startswith("/"):
        if p == WORKSPACE:
            return "."
        if not p.startswith(WORKSPACE + "/"):
            return None
        rel = p[len(WORKSPACE) + 1:]
    parts: List[str] = []
    for part in rel.split("/"):
        if part in ("", "."):
            continue
        if part == "..":
            if not parts:
                return None
            parts.pop()
        else:
            parts.append(part)
    return "/".join(parts) if parts else "."


def _quote(s: str) -> str:
    return "'" + s.replace("'", "'\\''") + "'"


def _permissions(mode: int, kind: str) -> str:
    bits = "rwxrwxrwx"
    out = "d" if kind == "dir" else "l" if kind == "symlink" else "-"
    for i in range(9):
        out += bits[i] if mode & (1 << (8 - i)) else "-"
    return out


def _bytes_of(data: WriteData) -> bytes:
    if isinstance(data, str):
        return data.encode()
    if isinstance(data, (bytes, bytearray)):
        return bytes(data)
    read = data.read()
    return read.encode() if isinstance(read, str) else bytes(read)


def _check_user(user: Optional[str], call: str) -> None:
    if user is not None and user not in ("root", "user"):
        raise UnsupportedException(f'{call} as "{user}"', 'Gregale sandboxes act as "user" or "root"')


def _owner_name(name: Optional[str]) -> str:
    """The session's user is "app" in the guest, and "user" here as in E2B."""
    return "user" if name in (None, "", "app") else str(name)


def _inside_only(err: SandboxException) -> bool:
    """Whether a refusal means the session cannot reach files outside /workspace."""
    code = problem_code(err)
    return code == "sandbox_path_outside_workspace" or (code == "sandbox_unsupported" and "files outside /workspace" in str(err))


@dataclass
class _Target:
    """Where a files call acts: its path for the API, and its user outside /workspace."""

    path: str
    outside: bool
    run_as: Optional[str] = None

    @property
    def absolute(self) -> str:
        return posixpath.normpath(posixpath.join(WORKSPACE, self.path))


class Filesystem:
    def __init__(self, conn: Connection) -> None:
        self._conn = conn
        # Set once the session has refused a path outside /workspace.
        self._inside_only = False

    def _entry(self, info: Dict[str, Any]) -> EntryInfo:
        path = posixpath.normpath(posixpath.join(WORKSPACE, info["path"]))
        kind = info.get("type", "file")
        ftype = FileType.DIR if kind == "dir" else FileType.SYMLINK if kind == "symlink" else FileType.FILE
        return EntryInfo(
            name=posixpath.basename(path) or "/",
            type=ftype,
            path=path,
            size=int(info.get("size", 0)),
            mode=int(info.get("mode", 0)),
            permissions=_permissions(int(info.get("mode", 0)), kind),
            owner=_owner_name(info.get("owner")),
            group=_owner_name(info.get("group")),
            modified_time=datetime.fromtimestamp(int(info.get("mtime_unix_ms", 0)) / 1000, tz=timezone.utc),
            symlink_target=info.get("link_target"),
        )

    def _target(self, path: str, user: Optional[str], call: str) -> _Target:
        rel = workspace_relative(path)
        if rel is not None:
            return _Target(rel, False)
        _check_user(user, call)
        return _Target(posixpath.normpath(posixpath.join(WORKSPACE, path)), True, "root" if user == "root" else None)

    def _reach(self, outside: bool, api: Callable[[], Any], command: Callable[[], Any]) -> Any:
        """Calls the files API, or the command that stands in for it in a
        session that cannot reach outside /workspace."""
        if not outside:
            return api()
        if not self._inside_only:
            try:
                return api()
            except SandboxException as err:
                if not _inside_only(err):
                    raise
                self._inside_only = True
        return command()

    def _shell(self, script: str, t: _Target, call: str, request_timeout: Optional[float]) -> str:
        """Runs a shell command for a path outside /workspace and answers its stdout."""
        res = self._conn.json("POST", "/exec", json_body={"cmd": ["/bin/sh", "-c", script], "run_as": t.run_as}, timeout=request_timeout)
        if res.get("exit_code") == 2:
            raise NotFoundException(f"{call}: {res.get('stderr', '').strip() or 'no such file or directory'}")
        if res.get("exit_code") != 0:
            raise SandboxException(f"{call}: {res.get('stderr', '').strip()}")
        return res.get("stdout", "")

    def read(self, path: str, format: str = "text", user: Optional[str] = None, request_timeout: Optional[float] = None) -> Any:
        """Reads a file as text (the default), bytes, or a stream of byte chunks."""
        if format not in ("text", "bytes", "stream"):
            raise InvalidArgumentException(f'format "{format}": use "text", "bytes" or "stream"')
        call = f"files.read({path})"
        t = self._target(path, user, call)

        def command() -> Any:
            plain, quoted = t.path.replace('"', ""), _quote(t.path)
            b64 = self._shell(
                f'[ -e {quoted} ] || {{ echo "no such file: {plain}" >&2; exit 2; }}; '
                f'[ "$(wc -c < {quoted})" -le {OUTSIDE_MAX_BYTES} ] || {{ echo "larger than {OUTSIDE_MAX_BYTES} bytes outside {WORKSPACE}" >&2; exit 1; }}; '
                f"base64 < {quoted}",
                t,
                call,
                request_timeout,
            )
            return io.BytesIO(base64.b64decode("".join(b64.split())))

        res = self._reach(
            t.outside,
            lambda: self._conn.call("GET", "/files", query={"path": t.path, "run_as": t.run_as}, accept="application/octet-stream", timeout=request_timeout),
            command,
        )
        if format == "stream":
            return _chunks(res)
        try:
            data = res.read()
        finally:
            res.close()
        return data if format == "bytes" else data.decode()

    def write(self, path: Union[str, List[WriteEntry]], data: Optional[WriteData] = None, user: Optional[str] = None, request_timeout: Optional[float] = None) -> Any:
        """Writes one file, or a list of WriteEntry; parent directories are created."""
        if isinstance(path, list):
            return self.write_files(path, user=user, request_timeout=request_timeout)
        if data is None:
            raise InvalidArgumentException(f"files.write({path}) needs data")
        return self._write_one(path, data, user, request_timeout)

    def write_files(self, files: List[WriteEntry], user: Optional[str] = None, request_timeout: Optional[float] = None) -> List[WriteInfo]:
        return [self._write_one(f.path, f.data, user, request_timeout) for f in files]

    def _write_one(self, path: str, data: WriteData, user: Optional[str], request_timeout: Optional[float]) -> WriteInfo:
        raw = _bytes_of(data)
        call = f"files.write({path})"
        t = self._target(path, user, call)
        if t.path == ".":
            raise InvalidArgumentException(f"{path} is a directory")

        def command() -> None:
            if len(raw) > OUTSIDE_MAX_BYTES:
                raise UnsupportedException(f"{call} of {len(raw)} bytes", f"this session writes files over {OUTSIDE_MAX_BYTES} bytes inside {WORKSPACE} only; start a new one")
            script = f"mkdir -p {_quote(posixpath.dirname(t.path))} && printf %s {_quote(base64.b64encode(raw).decode())} | base64 -d > {_quote(t.path)}"
            self._shell(script, t, call, request_timeout)

        self._reach(
            t.outside,
            lambda: self._conn.call("PUT", "/files", query={"path": t.path, "parents": True, "run_as": t.run_as}, body=raw, timeout=request_timeout).close(),
            command,
        )
        return WriteInfo(name=posixpath.basename(t.absolute), path=t.absolute, type=FileType.FILE)

    def list(self, path: str, depth: int = 1, user: Optional[str] = None, request_timeout: Optional[float] = None) -> List[EntryInfo]:
        t = self._target(path, user, f"files.list({path})")
        res = self._conn.json("GET", "/files:list", query={"path": t.path, "depth": depth, "run_as": t.run_as}, timeout=request_timeout)
        return [self._entry(e) for e in res.get("entries", []) if e["path"] != t.path]

    def exists(self, path: str, user: Optional[str] = None, request_timeout: Optional[float] = None) -> bool:
        call = f"files.exists({path})"
        t = self._target(path, user, call)

        def api() -> bool:
            try:
                self.get_info(path, user=user, request_timeout=request_timeout)
                return True
            except NotFoundException:
                return False
            except SandboxException as err:
                # As a shell's test: what the user may not see is not there.
                if problem_code(err) in ("sandbox_permission_denied", "sandbox_not_a_directory"):
                    return False
                raise

        return bool(self._reach(t.outside, api, lambda: self._shell(f"[ -e {_quote(t.path)} ] && echo yes || true", t, call, request_timeout).strip() == "yes"))

    def get_info(self, path: str, user: Optional[str] = None, request_timeout: Optional[float] = None) -> EntryInfo:
        t = self._target(path, user, f"files.get_info({path})")
        return self._entry(self._conn.json("GET", "/files:stat", query={"path": t.path, "run_as": t.run_as}, timeout=request_timeout))

    def make_dir(self, path: str, user: Optional[str] = None, request_timeout: Optional[float] = None) -> bool:
        """Creates a directory and its parents; False when it already existed."""
        existed = self.exists(path, user=user, request_timeout=request_timeout)
        call = f"files.make_dir({path})"
        t = self._target(path, user, call)
        self._reach(
            t.outside,
            lambda: self._conn.call("POST", "/files:mkdir", json_body={"path": t.path, "parents": True, "run_as": t.run_as}, timeout=request_timeout).close(),
            lambda: self._shell(f"mkdir -p {_quote(t.path)}", t, call, request_timeout),
        )
        # Asked for an existing path too: one that is a file is refused.
        return not existed

    def rename(self, old_path: str, new_path: str, user: Optional[str] = None, request_timeout: Optional[float] = None) -> EntryInfo:
        """Moves a file or directory; one that changes filesystem is copied, as mv does."""
        call = f"files.rename({old_path}, {new_path})"
        src, dst = self._target(old_path, user, call), self._target(new_path, user, call)
        t = _Target("", src.outside or dst.outside, src.run_as or dst.run_as)

        def api() -> None:
            try:
                self._conn.call("POST", "/files:rename", json_body={"from": src.path, "to": dst.path, "run_as": t.run_as}, timeout=request_timeout).close()
            except UnsupportedException as err:
                if not t.outside or "different filesystems" not in str(err):
                    raise
                # As mv: a copy, then the removal.
                self._shell(f"mv -T -- {_quote(src.absolute)} {_quote(dst.absolute)}", t, call, request_timeout)

        def refuse() -> None:
            raise UnsupportedException(call, f"this session renames inside {WORKSPACE} only; start a new one, or use a command")

        self._reach(t.outside, api, refuse)
        return self.get_info(new_path, user=user, request_timeout=request_timeout)

    def remove(self, path: str, user: Optional[str] = None, request_timeout: Optional[float] = None) -> None:
        call = f"files.remove({path})"
        t = self._target(path, user, call)
        try:
            self._reach(
                t.outside,
                lambda: self._conn.call("POST", "/files:remove", json_body={"path": t.path, "recursive": True, "run_as": t.run_as}, timeout=request_timeout).close(),
                lambda: self._shell(f"rm -rf -- {_quote(t.path)}", t, call, request_timeout),
            )
        except NotFoundException:
            pass

    def watch_dir(
        self,
        path: str,
        user: Optional[str] = None,
        request_timeout: Optional[float] = None,
        recursive: bool = False,
        timeout: Optional[float] = 60,
    ) -> "WatchHandle":
        """Watches a directory inside /workspace.

        It returns once the watch is in place, so a change made after it is
        seen; ``get_new_events`` on the handle returns the changes since the
        last call and ``stop`` ends the watch. ``timeout`` is in seconds and
        defaults to 60, as in E2B and the TypeScript shim; 0 watches as long
        as the plan lets one command run.
        """
        _check_user(user, "files.watch_dir")
        rel = workspace_relative(path)
        if rel is None:
            raise UnsupportedException(f"files.watch_dir({path})", f"a watch works inside {WORKSPACE}")
        query: Dict[str, Any] = {"path": rel, "recursive": "true" if recursive else "false"}
        if timeout is not None:
            query["timeout_ms"] = int(timeout * 1000)
        # The socket timeout bounds one read; an idle watch gets a keepalive
        # every 15 s.
        res = self._conn.call("GET", "/files:watch", query=query, accept="text/event-stream", timeout=max(request_timeout or 0, 60))
        events = _sse_events(res)
        try:
            first = next(events, None)
        except Exception:
            res.close()
            raise
        if first is None or first[0] != "ready":
            res.close()
            detail = (first[1] or {}).get("detail") if first else None
            raise SandboxException(detail or "the watch ended before it was ready")
        return WatchHandle(res, events)


class FilesystemEventType(str, Enum):
    """A change files.watch_dir reports, as E2B names them."""

    CHMOD = "chmod"
    CREATE = "create"
    REMOVE = "remove"
    RENAME = "rename"
    WRITE = "write"


@dataclass
class FilesystemEvent:
    """One change; name is relative to the watched directory."""

    name: str
    type: FilesystemEventType


class WatchHandle:
    """A running watch, read by a background thread."""

    def __init__(self, res: Any, events: Iterator[Tuple[str, Any]]) -> None:
        self._res = res
        self._events = events
        self._lock = threading.Lock()
        self._pending: List[FilesystemEvent] = []
        self._error: Optional[Exception] = None
        self._stopped = False
        self._thread = threading.Thread(target=self._read, name="gregale-watch", daemon=True)
        self._thread.start()

    def _read(self) -> None:
        try:
            for event, value in self._events:
                if event == "change":
                    with self._lock:
                        self._pending.append(FilesystemEvent(value["name"], FilesystemEventType(value["type"])))
                elif event == "error":
                    with self._lock:
                        self._error = SandboxException((value or {}).get("detail") or "the watch failed")
                elif event == "end":
                    break
        except Exception as err:  # the connection broke, or stop closed it
            with self._lock:
                if not self._stopped and self._error is None:
                    self._error = SandboxException(f"the watch stopped: {err}")
        finally:
            self._res.close()

    def get_new_events(self) -> List[FilesystemEvent]:
        """The changes seen since the last call. Once the watch has failed
        and its changes are read, the failure is raised."""
        with self._lock:
            events, self._pending = self._pending, []
            if not events and self._error is not None:
                raise self._error
            return events

    def stop(self) -> None:
        """Ends the watch."""
        with self._lock:
            self._stopped = True
        # Closing the response from here would wait for the reader thread,
        # which holds the stream's lock while it blocks for the next line (up
        # to the 15 s keepalive). Shutting the socket down wakes it at once;
        # the thread then closes the response.
        sock = _response_socket(self._res)
        if sock is not None:
            _wake_reader(sock)
        else:
            self._res.close()
        self._thread.join(timeout=5)


def _wake_reader(sock: socket.socket) -> None:
    """Ends a read of sock that another thread is blocked in."""
    try:
        sock.shutdown(socket.SHUT_RDWR)
    except OSError:
        pass
    if os.name == "nt":
        # There only closing the handle is sure to end a blocked read.
        try:
            socket.close(sock.detach())
        except OSError:
            pass


def _response_socket(res: Any) -> Optional[socket.socket]:
    """The socket under a urllib response, or None for another transport."""
    raw = getattr(getattr(res, "fp", None), "raw", None)
    sock = getattr(raw, "_sock", None)
    return sock if isinstance(sock, socket.socket) else None


def _sse_events(res: Any) -> Iterator[Tuple[str, Any]]:
    """The server-sent events in a response, as (event, data) pairs."""
    event: Optional[str] = None
    data: Optional[str] = None
    for raw in res:
        line = raw.decode("utf-8").rstrip("\r\n")
        if line.startswith("event: "):
            event = line[len("event: "):]
        elif line.startswith("data: "):
            data = line[len("data: "):]
        elif line == "":
            if event and data is not None:
                yield event, json.loads(data)
            event, data = None, None


def _chunks(res: Any, size: int = 64 << 10) -> Iterator[bytes]:
    try:
        while True:
            chunk = res.read(size)
            if not chunk:
                return
            yield chunk
    finally:
        res.close()
