"""What a sync keeps on this machine besides its record (ADR-20261218140941
amendments 3, 5 and 6), under the same directory and in the same shape as the
gregale CLI, so the two can take turns: the files a sync replaced
(undo_sync), and the contents both sides last agreed on, which edits of both
sides are merged against. The file hashes are the SDKs' own file.
"""

from __future__ import annotations

import datetime
import hashlib
import json
import os
import posixpath
import re
import secrets
import shutil
import time
import uuid
from dataclasses import dataclass, field
from typing import Any, Dict, Iterable, List, Optional, Set, Tuple

from . import wsync
from .chunks import CHUNK_THRESHOLD

_DAY = 24 * 60 * 60
#: How long replaced files are kept, and how much of them.
_TRASH_KEEP = 7 * _DAY
_TRASH_MAX_BYTES = 2 << 30
#: How long a directory's hashes and agreed contents outlast its last sync.
_STATE_KEEP = 14 * _DAY
#: The largest file merged; larger ones travel as chunks and are rarely edited by hand.
MERGE_MAX_BYTES = CHUNK_THRESHOLD - 1
_BASES_MAX_BYTES = 256 << 20
#: How many new files go into one pack rather than a file each.
_BASES_PACK_MIN = 64
_BASES_EXT, _PACK_EXT, _INDEX_EXT = ".bases", ".pack", ".index"
_HASHES_EXT = ".sdk-hashes"
#: How much older than its scan a file's last change must be for its hash to
#: be saved: a clock can tick slowly.
_SETTLE_NS = 2_000_000_000


def sha256(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def default_state_dir() -> str:
    """The CLI's state directory."""
    return os.path.join(wsync.user_cache_dir(), "gregale", "sync")


def _at(root: str, rel: str) -> str:
    return os.path.join(root, *rel.split("/"))


def _read(path: str) -> Optional[bytes]:
    try:
        with open(path, "rb") as f:
            return f.read()
    except OSError:
        return None


def _read_json(path: str) -> Any:
    try:
        return json.loads(_read(path) or b"null")
    except ValueError:
        return None


def _names(d: str) -> List[str]:
    try:
        return os.listdir(d)
    except OSError:
        return []


def _write_whole(file: str, parts: Iterable[bytes]) -> None:
    tmp = os.path.join(os.path.dirname(file), f".tmp-{uuid.uuid4()}")
    fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    try:
        with os.fdopen(fd, "wb") as f:
            for p in parts:
                f.write(p)
        os.replace(tmp, file)
    except BaseException:
        _remove(tmp)
        raise


def _remove(path: str) -> None:
    try:
        os.remove(path)
    except OSError:
        pass


def _older_than(path: str, seconds: float) -> bool:
    try:
        return time.time() - os.stat(path).st_mtime > seconds
    except OSError:
        return False


def _prune_state(state_dir: str, ext: str) -> None:
    """Removes state entries with this extension not used for _STATE_KEEP."""
    for name in _names(state_dir):
        full = os.path.join(state_dir, name)
        if name.endswith(ext) and _older_than(full, _STATE_KEEP):
            if os.path.isdir(full):
                shutil.rmtree(full, ignore_errors=True)
            else:
                _remove(full)


# ---- File hashes ------------------------------------------------------------


class HashFile:
    """One local directory's file hashes: a scan reads only the files whose
    size, times or inode changed since the last one. They decide what a sync
    plans; a pull hashes each file it replaces again. The TypeScript SDK
    shares the file."""

    def __init__(self, state_dir: str, local: str) -> None:
        self._file = os.path.join(state_dir, sha256(local.encode("utf-8", "surrogateescape"))[:32] + _HASHES_EXT)
        self._saved: Dict[str, Tuple[str, str]] = {}
        #: What this run used or added; files that are gone drop out of what is saved.
        self._live: Dict[str, Tuple[str, str, bool]] = {}
        self._added = False
        got = _read_json(self._file)
        try:
            if got and got["version"] == 1:
                self._saved = {p: (key, h) for p, key, h in got["files"]}
        except (KeyError, TypeError, ValueError):
            pass  # damaged: an empty cache
        self.begin()

    def begin(self) -> None:
        """Notes that a scan starts now."""
        self._since = time.time_ns()

    @staticmethod
    def _key(st: os.stat_result) -> str:
        return f"{st.st_dev}:{st.st_ino}:{st.st_size}:{st.st_mtime_ns}:{st.st_ctime_ns}"

    def get(self, rel: str, st: os.stat_result) -> Optional[str]:
        key = self._key(st)
        live = self._live.get(rel)
        if live:
            return live[1] if live[0] == key else None
        saved = self._saved.get(rel)
        if not saved or saved[0] != key:
            return None
        self._live[rel] = (key, saved[1], False)
        return saved[1]

    def put(self, rel: str, st: os.stat_result, digest: str) -> None:
        fresh = max(st.st_mtime_ns, st.st_ctime_ns) > self._since - _SETTLE_NS
        self._live[rel] = (self._key(st), digest, fresh)
        self._added = True

    def save(self) -> None:
        """Best effort: without the file the next sync reads every file again."""
        try:
            if not self._added and len(self._live) == len(self._saved):
                os.utime(self._file)
                return
            files = [[p, key, h] for p, (key, h, fresh) in self._live.items() if not fresh]
            os.makedirs(os.path.dirname(self._file), mode=0o700, exist_ok=True)
            _write_whole(self._file, [json.dumps({"version": 1, "files": files}, separators=(",", ":")).encode()])
            _prune_state(os.path.dirname(self._file), _HASHES_EXT)
        except (OSError, ValueError):
            pass


# ---- The contents both sides agreed on --------------------------------------


def mergeable(e: Optional[wsync.Entry]) -> bool:
    return e is not None and e.type == "file" and e.size <= MERGE_MAX_BYTES


def is_text(data: bytes) -> bool:
    if b"\0" in data:
        return False
    try:
        data.decode("utf-8")
        return True
    except UnicodeDecodeError:
        return False


def read_entry(root: str, e: wsync.Entry) -> Optional[bytes]:
    """A small local file, if it is still what e says."""
    try:
        if os.lstat(_at(root, e.path)).st_size > MERGE_MAX_BYTES:
            return None
    except OSError:
        return None
    data = _read(_at(root, e.path))
    return data if data is not None and sha256(data) == e.hash else None


class Bases:
    """The contents of one directory pair's record: a file per SHA-256, or
    many in a pack (pkg/wsync's bases.go)."""

    def __init__(self, state_file: str, inherit: Optional["Bases"] = None) -> None:
        #: Another pair's store, read for what this one does not hold.
        self._from = inherit
        self._dir = (state_file[: -len(".json")] if state_file.endswith(".json") else state_file) + _BASES_EXT
        #: Where the packs hold each content: pack, offset and size.
        self._packed: Optional[Dict[str, Tuple[str, int, int]]] = None

    def _load(self) -> Dict[str, Tuple[str, int, int]]:
        if self._packed is None:
            self._packed = {}
            for name in _names(self._dir):
                if not name.endswith(_INDEX_EXT):
                    continue
                pack = name[: -len(_INDEX_EXT)]
                idx = _read_json(os.path.join(self._dir, name))
                try:
                    # A pack that is cut short, or without an index, is as good as missing.
                    if idx["version"] != 1 or os.stat(os.path.join(self._dir, pack + _PACK_EXT)).st_size != idx["size"]:
                        continue
                    self._packed.update({h: (pack, int(off), int(size)) for h, (off, size) in idx["files"].items()})
                except (OSError, KeyError, TypeError, ValueError, AttributeError):
                    continue
        return self._packed

    def _unpack(self, digest: str) -> Optional[bytes]:
        at = self._load().get(digest)
        if at is None or not 0 <= at[2] <= MERGE_MAX_BYTES:
            return None
        try:
            with open(os.path.join(self._dir, at[0] + _PACK_EXT), "rb") as f:
                f.seek(at[1])
                data = f.read(at[2])
        except (OSError, ValueError):
            return None
        return data if sha256(data) == digest else None

    def get(self, digest: str) -> Optional[bytes]:
        data = _read(os.path.join(self._dir, digest))
        if data is None or sha256(data) != digest:
            data = self._unpack(digest)
        return data if data is not None or self._from is None else self._from.get(digest)

    def put(self, digest: str, data: bytes) -> None:
        os.makedirs(self._dir, mode=0o700, exist_ok=True)
        _write_whole(os.path.join(self._dir, digest), [data])

    def keep(self, root: str, base: List[wsync.Entry]) -> None:
        """Makes the store hold the text files of base, read from the local
        tree, and nothing else. Best effort: a file missing from it is a
        conflict when both sides edit it."""
        try:
            self._keep(root, base)
        except OSError:
            pass
        self._packed = None

    def _keep(self, root: str, base: List[wsync.Entry]) -> None:
        os.makedirs(self._dir, mode=0o700, exist_ok=True)
        self._packed = None
        packed = self._load()
        have = set(_names(self._dir))
        want: Set[str] = set()
        missing: List[wsync.Entry] = []
        total = 0
        for e in base:
            if not mergeable(e) or e.hash in want:
                continue
            total += e.size
            if total > _BASES_MAX_BYTES:
                break
            want.add(e.hash)
            if e.hash not in packed and e.hash not in have:
                missing.append(e)
        # A pack mostly gone is replaced: what it still holds moves on.
        held: Dict[str, int] = {}
        live: Dict[str, int] = {}
        for h, (pack, _, size) in packed.items():
            held[pack] = held.get(pack, 0) + size
            if h in want:
                live[pack] = live.get(pack, 0) + size
        packs = {p for p, size in held.items() if live.get(p, 0) > 0 and live[p] * 2 >= size}
        moved = sorted(h for h, at in packed.items() if h in want and at[0] not in packs and h not in have)

        def contents() -> Iterable[Tuple[str, bytes]]:
            for e in missing:
                data = read_entry(root, e)
                if data is not None:  # else edited since: the next sync has a new version of it
                    # A file that is not text is recorded empty, so the next sync does not read it again.
                    yield e.hash, data if is_text(data) else b""
            for h in moved:
                data = self._unpack(h)
                if data is not None:
                    yield h, data

        if len(missing) + len(moved) < _BASES_PACK_MIN:
            for h, data in contents():
                self.put(h, data)
        else:
            pack, files, size = secrets.token_hex(8), {}, 0

            def body() -> Iterable[bytes]:
                nonlocal size
                for h, data in contents():
                    files[h] = [size, len(data)]
                    size += len(data)
                    yield data

            _write_whole(os.path.join(self._dir, pack + _PACK_EXT), body())
            # Written after its pack: a pack without one was cut short.
            _write_whole(os.path.join(self._dir, pack + _INDEX_EXT), [json.dumps({"version": 1, "size": size, "files": files}).encode()])
            packs.add(pack)
        for name in have:
            if name not in want and re.sub(r"\.(pack|index)$", "", name) not in packs:
                _remove(os.path.join(self._dir, name))
        os.utime(self._dir)
        _prune_state(os.path.dirname(self._dir), _BASES_EXT)


# ---- The files a sync replaced ----------------------------------------------


def _parse_time(at: str) -> float:
    """An RFC 3339 time, as Go writes it (up to nanoseconds), in seconds."""
    m = re.match(r"^(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d)(?:\.(\d+))?(Z|[+-]\d\d:\d\d)$", at)
    if not m:
        raise ValueError(f"not a time: {at}")
    zone = "+00:00" if m.group(3) == "Z" else m.group(3)
    return datetime.datetime.fromisoformat(f"{m.group(1)}.{(m.group(2) or '0')[:6]:0<6}{zone}").timestamp()


@dataclass
class _Run:
    id: str
    at: str
    local: str
    sandbox_id: Optional[str]
    files: List[wsync.Replaced]

    @property
    def bytes(self) -> int:
        return sum(f.entry.size for f in self.files)

    @property
    def age(self) -> float:
        return time.time() - _parse_time(self.at)

    def to_json(self) -> Dict[str, Any]:
        out: Dict[str, Any] = {"version": 1, "id": self.id, "at": self.at, "local": self.local}
        if self.sandbox_id:
            out["sandbox_id"] = self.sandbox_id
        out["files"] = [{**f.entry.to_json(), "now": f.now} for f in self.files]
        return out


def _read_run(trash: str, run_id: str) -> Optional[_Run]:
    d = _read_json(os.path.join(trash, run_id, "manifest.json"))
    try:
        if d["version"] != 1 or d["id"] != run_id:
            return None
        run = _Run(run_id, d["at"], d["local"], d.get("sandbox_id"), [wsync.Replaced(wsync.Entry.from_json(f), f["now"]) for f in d["files"]])
        _parse_time(run.at)
        return run
    except (KeyError, TypeError, ValueError, AttributeError):
        return None


def _read_runs(trash: str) -> List[_Run]:
    """Every kept run, newest first."""
    runs = [r for r in (_read_run(trash, name) for name in _names(trash)) if r]
    return sorted(runs, key=lambda r: _parse_time(r.at), reverse=True)


class Keeper:
    """Keeps the local files one sync replaces; every keep() adds to one run."""

    def __init__(self, state_dir: str, local: str, sandbox_id: Optional[str]) -> None:
        self._trash = os.path.join(state_dir, "trash")
        self._local = local
        self._sandbox_id = sandbox_id
        self._run: Optional[_Run] = None

    @property
    def id(self) -> Optional[str]:
        """The run's ID once it kept something."""
        return self._run.id if self._run else None

    def keep(self, files: List[wsync.Replaced]) -> None:
        """apply_pull's preserve: it stops the sync, with nothing changed, when the files cannot be kept."""
        if not files:
            return
        now = datetime.datetime.now(datetime.timezone.utc)
        run = self._run or _Run(f"{now:%Y%m%d-%H%M%S}-{secrets.token_hex(4)}", f"{now:%Y-%m-%dT%H:%M:%S.%f}Z", self._local, self._sandbox_id, [])
        d = os.path.join(self._trash, run.id)
        try:
            for f in files:
                self._keep_file(d, f.entry)
            run.files.extend(files)
            # Written last: a run without it was cut short and is not listed.
            _write_whole(os.path.join(d, "manifest.json"), [json.dumps(run.to_json()).encode()])
        except (OSError, ValueError) as err:
            if self._run is None:
                shutil.rmtree(d, ignore_errors=True)
            raise OSError(f"could not keep the files this sync replaces: {err}") from err
        self._run = run
        self._prune(run.id)

    def _keep_file(self, d: str, e: wsync.Entry) -> None:
        src, dst = _at(self._local, e.path), _at(os.path.join(d, "files"), e.path)
        os.makedirs(os.path.dirname(dst), mode=0o700, exist_ok=True)
        if e.type == "symlink":
            target = wsync.read_link(src)
            try:
                wsync.make_link(target, dst, os.path.isdir(src))
            except OSError:  # an account that may not make links: its target in a file, as Git does
                _write_whole(dst, [os.fsencode(target)])
            return
        # A sync replaces a file by rename and deletes it by unlink, so a hard
        # link keeps the contents.
        try:
            os.link(src, dst)
        except OSError:
            shutil.copyfile(src, dst)
            os.chmod(dst, 0o600)

    def _prune(self, keep: str) -> None:
        """Removes runs past the keep time, then the oldest until the rest fits."""
        runs = _read_runs(self._trash)
        total = 0
        for r in runs:
            total += r.bytes
            if r.id != keep and (r.age > _TRASH_KEEP or total > _TRASH_MAX_BYTES):
                total -= r.bytes
                shutil.rmtree(os.path.join(self._trash, r.id), ignore_errors=True)
        # A run without a manifest was cut short; another sync may be writing
        # one now, so only old ones go.
        known = {r.id for r in runs}
        for name in _names(self._trash):
            if name not in known and _older_than(os.path.join(self._trash, name), _DAY):
                shutil.rmtree(os.path.join(self._trash, name), ignore_errors=True)


@dataclass
class KeptSync:
    """The local files one sync (or undo) replaced."""

    id: str
    at: datetime.datetime
    sandbox_id: Optional[str]
    replaced: int
    deleted: int
    bytes: int
    paths: List[str]


@dataclass
class UndoSyncResult:
    #: False when files changed since that sync: nothing was restored, and
    #: ``conflicts`` lists them.
    applied: bool
    #: The sync undone.
    from_id: str
    restored: int = 0
    conflicts: List[wsync.Conflict] = field(default_factory=list)
    #: What this undo replaced: ``undo_sync(d, from_id=kept_as)`` brings it back.
    kept_as: Optional[str] = None


def _runs_of(local_dir: str, state_dir: Optional[str]) -> Tuple[str, str, List[_Run]]:
    local = os.path.abspath(local_dir)
    trash = os.path.join(state_dir or default_state_dir(), "trash")
    return local, trash, [r for r in _read_runs(trash) if r.local == local and r.age <= _TRASH_KEEP]


def _kept_link(full: str) -> str:
    if os.path.islink(full):
        return wsync.read_link(full)
    with open(full, "rb") as f:
        return os.fsdecode(f.read())


def kept_exec(state_dir: str, local: str) -> Dict[Tuple[str, str], bool]:
    """Which files the kept syncs of local replaced were executable, by path
    and hash, for a system that cannot say so itself (wsync.recall_exec_from)."""
    if wsync.KEEPS_EXEC:
        return {}
    runs = reversed(_runs_of(local, state_dir)[2])  # the newest decides
    return {(f.entry.path, f.entry.hash): wsync.version(f.entry).endswith(":x") for r in runs for f in r.files}


def kept_syncs(local_dir: str, *, state_dir: Optional[str] = None) -> List[KeptSync]:
    """The syncs of local_dir in the last 7 days that replaced or deleted local files, newest first."""
    out = []
    for r in _runs_of(local_dir, state_dir)[2]:
        deleted = sum(1 for f in r.files if f.now == wsync.ABSENT)
        at = datetime.datetime.fromtimestamp(_parse_time(r.at), datetime.timezone.utc)
        out.append(KeptSync(r.id, at, r.sandbox_id, len(r.files) - deleted, deleted, r.bytes, [f.entry.path for f in r.files]))
    return out


def undo_sync(local_dir: str, *, from_id: Optional[str] = None, path: Optional[str] = None, force: bool = False, state_dir: Optional[str] = None) -> UndoSyncResult:
    """Brings back the local files a sync replaced or deleted, all or nothing.

    from_id is a SyncResult's kept_as or a KeptSync's id (default: the latest
    sync); path restores only that file or directory. Files that changed since
    are conflicts unless force; what an undo replaces is kept as well. It
    needs no sandbox: the next sync sends the restored files to it.
    """
    local, trash, runs = _runs_of(local_dir, state_dir)
    run = next((r for r in runs if from_id in (None, "latest", r.id)), None)
    if run is None:
        raise ValueError(f"no sync of {local}{f' with ID {from_id}' if from_id else ''} is kept")
    only = posixpath.normpath(path.replace(os.sep, "/")).strip("/") if path else "."
    files = [f for f in run.files if wsync.valid_path(f.entry.path) and (only in (".", f.entry.path) or f.entry.path.startswith(only + "/"))]
    if not files:
        raise ValueError(f"sync {run.id} kept nothing at {only}")
    kept = os.path.join(trash, run.id, "files")
    ops = []
    for f in files:
        op = wsync.StreamOp(kind="put", path=f.entry.path, type=f.entry.type, mode=f.entry.mode, size=f.entry.size)
        if f.entry.type == "symlink":
            op.target = _kept_link(_at(kept, f.entry.path))
        else:
            op.hash, op.source = f.entry.hash, _at(kept, f.entry.path)
        ops.append(op)
    keeper = Keeper(state_dir or default_state_dir(), local, run.sandbox_id)
    res = wsync.apply_pull(
        local,
        ops,
        {f.entry.path: wsync.version(f.entry) for f in files},
        {f.entry.path: f.now for f in files},
        {},
        preserve=keeper.keep,
        force=force,
        own_links=True,
    )
    if res.applied:
        # A sync carries only the executable bit; a file kept here gets its own mode back.
        for f in files:
            if f.entry.type == "file" and f.entry.mode:
                os.chmod(_at(local, f.entry.path), f.entry.mode & 0o777)
    return UndoSyncResult(res.applied, run.id, res.written, res.conflicts, keeper.id)
