"""Workspace sync's core, ported from Gregale's pkg/wsync (ADR-20261218140941
slice 6): the ignore rules that pick a tree's files, the manifest that hashes
them, the three-way plan, the apply stream (a PAX-annotated gzip tar) and the
local side of a pull. It must select, hash and plan exactly as the Go package
does; tests/wsync_vectors.json, which that package writes, checks it.

Paths are str throughout; Python orders str by code point, which is the
UTF-8 byte order Go sorts by.
"""

from __future__ import annotations

import functools
import gzip
import hashlib
import io
import json
import os
import posixpath
import re
import shutil
import stat
import sys
import tarfile
import tempfile
import time
import unicodedata
import uuid
import zlib
from concurrent.futures import ThreadPoolExecutor
from dataclasses import dataclass, field
from typing import Callable, Dict, Iterable, List, Optional, Protocol, Sequence, Set, Tuple, Union

from .gitignore import canonical_segment, find_repo, fold_segment, git_config, git_excludes_file, trim_pattern

STAGING_PREFIX = ".gregale-sync-"
DEFAULT_IGNORE = ["node_modules/", ".venv/", "__pycache__/", ".pytest_cache/", ".mypy_cache/", ".DS_Store", ".gregale-workspace"]
MAX_PATTERNS = 4096
MAX_PATTERN_BYTES = 1024
#: A rebased line: a pattern under its directory's (escaped) path and "/**/".
MAX_LINE_BYTES = MAX_PATTERN_BYTES + 2 * 4096 + 8
#: The whole list, sent with each manifest request.
MAX_PATTERN_LIST_BYTES = 448 << 10
ABSENT = "-"
CONFLICT_COPY_SUFFIX = ".remote-conflict"
_IGNORE_FILES = (".gitignore", ".gregaleignore")


@dataclass
class Entry:
    """One file or link of a tree, as pkg/wsync's Entry."""

    path: str
    type: str  # "file" or "symlink"
    hash: str
    mode: int = 0
    size: int = 0

    def to_json(self) -> Dict[str, object]:
        out: Dict[str, object] = {"path": self.path, "type": self.type}
        if self.mode:
            out["mode"] = self.mode
        if self.size:
            out["size"] = self.size
        out["hash"] = self.hash
        return out

    @classmethod
    def from_json(cls, d: Dict[str, object]) -> "Entry":
        return cls(path=str(d["path"]), type=str(d["type"]), hash=str(d["hash"]), mode=int(d.get("mode") or 0), size=int(d.get("size") or 0))  # type: ignore[arg-type]


Index = Dict[str, Entry]


@dataclass
class Conflict:
    path: str
    local: str
    remote: str
    base: str

    def to_json(self) -> Dict[str, str]:
        return {"path": self.path, "local": self.local, "remote": self.remote, "base": self.base}


@dataclass(frozen=True)
class ChunkRef:
    """Names one chunk of a file."""

    hash: str
    size: int


@dataclass
class Op:
    kind: str  # "put" or "delete"
    path: str
    base: str
    entry: Optional[Entry] = None
    #: When set, a put file is sent as its chunk list (chunks.py).
    chunks: Optional[List[ChunkRef]] = None


#: A side's directories that hold nothing synced: True for one that holds what
#: the sync skips.
Dirs = Dict[str, bool]


@dataclass
class SyncPlan:
    push: List[Op] = field(default_factory=list)
    pull: List[Op] = field(default_factory=list)
    keep_both: List[str] = field(default_factory=list)
    conflicts: List[Conflict] = field(default_factory=list)
    left_local: List[str] = field(default_factory=list)
    left_remote: List[str] = field(default_factory=list)
    in_sync: int = 0


def conflict_copy(p: str) -> str:
    return p + CONFLICT_COPY_SUFFIX


def new_index(entries: Iterable[Entry]) -> Index:
    return {e.path: e for e in entries}


#: Windows has no executable bit. What the sandbox's file has is remembered
#: there, as Git does with core.fileMode=false, so a pulled script does not
#: look changed and lose its bit in the next push.
KEEPS_EXEC = os.name != "nt"


def recall_exec(e: Entry, executable: bool) -> None:
    """Gives a local file's entry the executable bit this system cannot hold."""
    if not KEEPS_EXEC and e.type == "file":
        e.mode = 0o755 if executable else 0o644


def recall_exec_from(local: Index, base: Index, remote: Index, kept: Dict[Tuple[str, str], bool]) -> None:
    """recall_exec for a scan. kept says which files a sync replaced here were
    executable, by path and hash (synckeep.kept_exec): an undo brings them
    back. Otherwise it is the bit both sides last agreed on; for a file never
    synced, that of the sandbox's file at the path; and for one the sandbox
    does not have, that of a file with these contents that is gone from here:
    it was renamed."""
    if KEEPS_EXEC:
        return
    moved = {e.hash for p, e in base.items() if p not in local and _executable(e)}
    for p, e in local.items():
        b = base.get(p)
        if b is not None and b.hash == e.hash:
            recall_exec(e, _executable(b))
        elif (p, e.hash) in kept:
            recall_exec(e, kept[p, e.hash])
        elif b is not None or p in remote:
            recall_exec(e, _executable(b or remote[p]))
        else:
            recall_exec(e, e.hash in moved)


def _executable(e: Entry) -> bool:
    return version(e).endswith(":x")


def version(e: Optional[Entry]) -> str:
    """What a sync compares: type, contents and the executable bit."""
    if e is None:
        return ABSENT
    v = f"{e.type[0]}:{e.hash}"
    if e.type == "file" and e.mode & 0o111:
        v += ":x"
    return v


_HASH = re.compile(r"[0-9a-f]{64}")
_VERSION = re.compile(r"([fs]):([0-9a-f]{64})(?::(x))?")


def valid_hash(h: str) -> bool:
    return _HASH.fullmatch(h) is not None


def valid_version(v: str) -> bool:
    if v == ABSENT:
        return True
    m = _VERSION.fullmatch(v)
    return m is not None and (m.group(3) is None or m.group(1) == "f")


def _not_utf8(name: str) -> bool:
    return any(c == "\ufffd" or "\ud800" <= c <= "\udfff" for c in name)


_UUID = re.compile(r"[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}")


def _is_staging_name(name: str) -> bool:
    """A name a sync makes for its own use (a staging directory, a git
    bundle on its way in), skipped at any depth."""
    if not name.startswith(STAGING_PREFIX):
        return False
    rest = name[len(STAGING_PREFIX):]
    if rest.startswith("bundle-"):
        rest = rest[len("bundle-"):]
    return _UUID.fullmatch(rest) is not None


def valid_path(p: str) -> bool:
    """A clean, slash-separated, relative path inside the sync root. Line
    breaks are refused: a fetch names its paths one per line. So is a name
    that is not UTF-8 (U+FFFD once it has been through JSON, a surrogate as
    Python reads it from disk): the two sides would name different paths."""
    if p in ("", ".") or any(c in p for c in "\\\0\n\r") or _not_utf8(p):
        return False
    return all(s not in ("", ".", "..") for s in p.split("/"))


def read_link(full: str) -> str:
    """A link's target with the slashes the sandbox uses: Windows stores backslashes."""
    target = os.readlink(full)
    return target.replace("\\", "/") if os.name == "nt" else target


def make_link(target: str, full: str, directory: bool) -> None:
    """Makes a link to target. Windows keeps targets with backslashes, and
    whether each is a directory."""
    if os.name != "nt":
        os.symlink(target, full)
        return
    try:
        os.symlink(target.replace("/", "\\"), full, target_is_directory=directory)
    except OSError as err:
        if getattr(err, "winerror", None) != 1314:
            raise
        raise PermissionError(err.errno, "this Windows account may not make links; turn on Developer Mode", target) from err


def can_link() -> bool:
    """Whether this account may make links: on Windows it takes Developer Mode or an administrator."""
    if os.name != "nt":
        return True
    with tempfile.TemporaryDirectory() as d:
        try:
            make_link("target", os.path.join(d, "link"), False)
        except OSError:
            return False
    return True


def hold_links(plan: SyncPlan, base: Index, local: Index, remote: Index) -> List[str]:
    """The links plan would make here, planned instead as they were after the
    last sync, on both sides: for an account that may not make them."""
    pulls = [op.path for op in plan.pull if op.entry is not None and op.entry.type == "symlink"]
    held = sorted(pulls + [p for p in plan.keep_both if remote[p].type == "symlink"])
    if not held or can_link():
        return []
    for p in held:
        for side in (local, remote):
            if p in base:
                side[p] = base[p]
            else:
                side.pop(p, None)
    return held


def hash_link(target: str) -> str:
    return hashlib.sha256(os.fsencode(target)).hexdigest()


# ---- Go's path.Match, exactly ----------------------------------------------


class _BadPattern(ValueError):
    pass


def _scan_chunk(p: str) -> Tuple[bool, str, str]:
    star = False
    while p and p[0] == "*":
        p = p[1:]
        star = True
    inrange = False
    i = 0
    while i < len(p):
        c = p[i]
        if c == "\\":
            if i + 1 < len(p):
                i += 1
        elif c == "[":
            inrange = True
        elif c == "]":
            inrange = False
        elif c == "*" and not inrange:
            return star, p[:i], p[i:]
        i += 1
    return star, p, ""


def _get_esc(chunk: str) -> Tuple[str, str]:
    if not chunk or chunk[0] in "-]":
        raise _BadPattern()
    if chunk[0] == "\\":
        chunk = chunk[1:]
        if not chunk:
            raise _BadPattern()
    r, rest = chunk[0], chunk[1:]
    if not rest:
        raise _BadPattern()
    return r, rest


def _match_chunk(chunk: str, s: str) -> Optional[str]:
    failed = False
    while chunk:
        failed = failed or not s
        c = chunk[0]
        if c == "[":
            r = ""
            if not failed:
                r, s = s[0], s[1:]
            chunk = chunk[1:]
            negated = False
            if chunk and chunk[0] == "^":
                negated, chunk = True, chunk[1:]
            match = False
            nrange = 0
            while True:
                if chunk and chunk[0] == "]" and nrange > 0:
                    chunk = chunk[1:]
                    break
                lo, chunk = _get_esc(chunk)
                hi = lo
                if chunk and chunk[0] == "-":
                    hi, chunk = _get_esc(chunk[1:])
                match = match or (not failed and lo <= r <= hi)
                nrange += 1
            failed = failed or match == negated
        elif c == "?":
            if not failed:
                failed = s[0] == "/"
                s = s[1:]
            chunk = chunk[1:]
        else:
            if c == "\\":
                chunk = chunk[1:]
                if not chunk:
                    raise _BadPattern()
            if not failed:
                failed = chunk[0] != s[0]
                s = s[1:]
            chunk = chunk[1:]
    return None if failed else s


def path_match(pattern: str, name: str) -> bool:
    """Go's path.Match: '*' and '?' never cross '/'; raises ValueError on a malformed pattern."""
    p, n = pattern, name
    while p:
        star, chunk, p = _scan_chunk(p)
        if star and not chunk:
            return "/" not in n
        err: Optional[BaseException] = None
        t: Optional[str] = None
        try:
            t = _match_chunk(chunk, n)
        except _BadPattern as e:
            err = e
        if t is not None and (not t or p):
            n = t
            continue
        if err is not None:
            raise err
        if star:
            found = False
            i = 0
            while i < len(n) and n[i] != "/":
                u = _match_chunk(chunk, n[i + 1 :])
                if u is not None:
                    if not p and u:
                        i += 1
                        continue
                    n = u
                    found = True
                    break
                i += 1
            if found:
                continue
        while p:
            _, chunk, p = _scan_chunk(p)
            _match_chunk(chunk, "")
        return False
    return not n


@functools.lru_cache(maxsize=2 * MAX_PATTERNS)
def _segment_test(pattern: str) -> Callable[[str], bool]:
    """path_match for one valid pattern and many names without a '/'. Nearly
    every ignore pattern is a plain name or has one '*', which str's own
    methods match many times faster."""
    if any(c in pattern for c in "?[\\") or pattern.count("*") > 1:
        return functools.partial(path_match, pattern)
    before, star, after = pattern.partition("*")
    if not star:
        return pattern.__eq__
    least = len(before) + len(after)
    return lambda name: len(name) >= least and name.startswith(before) and name.endswith(after)


def _valid_glob(segment: str) -> bool:
    try:
        path_match(segment, "")
        return True
    except _BadPattern:
        return False


# ---- Ignore rules -----------------------------------------------------------


@dataclass
class _Pattern:
    segments: List[str]
    anchored: bool = False
    dir_only: bool = False
    negate: bool = False


def _parse_pattern(line: str) -> Optional[_Pattern]:
    line = trim_pattern(line)
    if line == "" or line.startswith("#"):
        return None
    p = _Pattern(segments=[])
    if line.startswith("!"):
        p.negate, line = True, line[1:]
    elif line.startswith("\\") and len(line) > 1 and line[1] in "!#":
        line = line[1:]
    if line.endswith("/"):
        p.dir_only, line = True, line.rstrip("/")
    if line.startswith("/"):
        p.anchored, line = True, line.lstrip("/")
    if line == "":
        return None
    if "/" in line:
        p.anchored = True
    p.segments = [canonical_segment(s) for s in line.split("/")]
    for s in p.segments:
        if s == "":
            raise ValueError(f"ignore pattern {json.dumps(line)} has an empty path segment")
        if not _valid_glob(s):
            raise ValueError(f"ignore pattern {json.dumps(line)}: syntax error in pattern")
    return p


def _glob_segments(parts: List[str], pat: List[str]) -> bool:
    if not pat:
        return not parts
    if pat[0] == "**":
        rest = pat[1:]
        if not rest:
            return len(parts) > 0
        return any(_glob_segments(parts[skip:], rest) for skip in range(len(parts) + 1))
    if not parts or not _segment_test(pat[0])(parts[0]):
        return False
    return _glob_segments(parts[1:], pat[1:])


class Matcher:
    """Decides which paths a sync skips, with .gitignore grammar; the last matching pattern decides."""

    def __init__(self, lines: Iterable[str] = ()) -> None:
        self._patterns: List[_Pattern] = []
        self._raw: List[str] = []
        #: Ignore files the scan finds match in any letter case, as Git's core.ignorecase makes them.
        self.fold = False
        self.add(list(lines))

    def add(self, lines: List[str]) -> None:
        if len(self._raw) + len(lines) > MAX_PATTERNS:
            raise ValueError(f"at most {MAX_PATTERNS} ignore patterns")
        total = sum(len(r.encode()) for r in self._raw)
        for line in lines:
            if len(line.encode()) > MAX_LINE_BYTES or any(c in line for c in "\0\n\r"):
                raise ValueError(f"an ignore pattern is at most {MAX_LINE_BYTES} bytes on one line")
            total += len(line.encode())
            if total > MAX_PATTERN_LIST_BYTES:
                raise ValueError(f"the ignore patterns total more than {MAX_PATTERN_LIST_BYTES} bytes")
            p = _parse_pattern(line)
            if p is not None:
                self._patterns.append(p)
                self._raw.append(line)

    @property
    def patterns(self) -> List[str]:
        """The lines the sandbox is sent, so both sides skip the same paths."""
        return list(self._raw)

    def ignored(self, rel: str, is_dir: bool) -> bool:
        parts = rel.split("/")
        return any(self._ignored_one(parts[: i + 1], i < len(parts) - 1 or is_dir) for i in range(len(parts)))

    def ignored_entry(self, rel: str, is_dir: bool) -> bool:
        return self._ignored_one(rel.split("/"), is_dir)

    def _ignored_one(self, parts: List[str], is_dir: bool) -> bool:
        name = parts[-1]
        # .git in any letter case: a case-insensitive filesystem opens .GIT as .git.
        if name.lower() == ".git" or _is_staging_name(name) or (len(parts) == 1 and name.startswith(STAGING_PREFIX)):
            return True
        ignored = False
        for p in self._patterns:
            if p.dir_only and not is_dir:
                continue
            hit = _glob_segments(parts, p.segments) if p.anchored else _segment_test(p.segments[0])(name)
            if hit:
                ignored = not p.negate
        return ignored


class WalkMatcher:
    """Answers Matcher.ignored for many paths that come in a tree's order, as
    a manifest lists them: a directory's own name is tested once and not again
    for each path beneath it. Any order gives the right answers. The matcher
    must not change meanwhile."""

    def __init__(self, matcher: Matcher) -> None:
        self._matcher = matcher
        #: The last path's directories tested so far, from the top;
        #: _skipped says the last of them is ignored.
        self._dirs: List[str] = []
        self._skipped = False

    def ignored(self, rel: str, is_dir: bool) -> bool:
        parents = rel.split("/")[:-1]
        same = 0
        while same < len(self._dirs) and same < len(parents) and self._dirs[same] == parents[same]:
            same += 1
        if self._skipped and same == len(self._dirs):
            return True
        self._skipped = False
        while same < len(parents):
            same += 1
            self._dirs = parents[:same]
            if self._matcher.ignored_entry("/".join(self._dirs), True):
                self._skipped = True
                return True
        self._dirs = parents
        return self._matcher.ignored_entry(rel, is_dir)


def _escape_glob(p: str) -> str:
    """Escapes a literal path's glob characters (app/[slug], notes[), so a rebased pattern matches it as named."""
    return re.sub(r"([\\*?\[])", r"\\\1", p)


def _escape_line(p: str) -> str:
    """pkg/wsync's escapeLine: _escape_glob for the end of a line, whose blanks are trimmed."""
    return re.sub(r"([ \t])\Z", r"[\1]", _escape_glob(p))


def _rebase(d: str, p: _Pattern) -> str:
    d = _escape_glob(d)
    body = "/".join(p.segments)
    if d == "." and p.anchored:
        body = "/" + body
    elif d != "." and p.anchored:
        body = f"/{d}/{body}"
    elif d != ".":
        body = f"/{d}/**/{body}"
    if p.dir_only:
        body += "/"
    if p.negate:
        body = "!" + body
    elif body.startswith(("!", "#")):
        body = "\\" + body
    return body


#: A pattern, and the segments its file stands above the sync root by.
_FoundPattern = Tuple[_Pattern, List[str]]


def _keep_named(found: List[_FoundPattern], depth: int) -> List[_FoundPattern]:
    """Drops the patterns that ignore the sync root, or a directory between it
    and the repository's top, depth segments up: the user named that directory
    to be synced. One that a later negated pattern overrules there ignores no
    such directory and stays: with "*" and "!*/", "*" still holds for the files
    in it."""
    drop = set()
    for up in range(depth):
        for i in range(len(found) - 1, -1, -1):
            p, below = found[i]
            if up >= len(below):
                continue
            parts = below[: len(below) - up]
            if not (_glob_segments(parts, p.segments) if p.anchored else path_match(p.segments[0], parts[-1])):
                continue
            if p.negate:
                break
            drop.add(i)
    return [f for i, f in enumerate(found) if i not in drop]


def _beneath(p: _Pattern, below: List[str]) -> List[_Pattern]:
    """The patterns that do in the directory below what p does in the one above it."""
    if not below or not p.anchored:
        return [p]
    return [_Pattern(rest, p.anchored, p.dir_only, p.negate) for rest in _rest_beneath(p.segments, below)]


def _rest_beneath(pat: List[str], d: List[str]) -> List[List[str]]:
    if not pat:
        return []
    if not d:
        return [pat]
    if pat[0] == "**":
        return _rest_beneath(pat, d[1:]) + _rest_beneath(pat[1:], d)
    return _rest_beneath(pat[1:], d[1:]) if path_match(pat[0], d[0]) else []


def _lines_beneath(found: List[_FoundPattern], depth: int) -> List[str]:
    """What the found patterns do beneath the sync root, depth segments below
    the repository's top, as lines."""
    return [_rebase(".", q) for p, below in _keep_named(found, depth) for q in _beneath(p, below)]


def parse_ignore_file(d: str, data: str, below: Sequence[str] = (), fold: bool = False) -> List[str]:
    """An ignore file found in d (root-relative, "." for the root), as
    root-relative lines; or one above the root by the segments of below."""
    patterns = _read_patterns(d, data, fold)
    if below:
        return _lines_beneath([(p, list(below)) for p in patterns], len(below))
    return [_rebase(d, p) for p in patterns]


def _read_patterns(d: str, data: str, fold: bool) -> List[_Pattern]:
    out: List[_Pattern] = []
    lines = (data[1:] if data.startswith("\ufeff") else data).split("\n")
    if lines and lines[-1] == "":
        lines.pop()
    for line in lines:
        line = line.rstrip("\r")
        if len(line.encode()) > MAX_PATTERN_BYTES:
            raise ValueError(f"{posixpath.join(d, '.gitignore')}: an ignore line is over {MAX_PATTERN_BYTES} bytes")
        try:
            p = _parse_pattern(line)
        except ValueError:
            continue  # git skips a line it cannot read; so does sync
        if p is None:
            continue
        if fold:
            p.segments = [fold_segment(s) for s in p.segments]
        out.append(p)
    return out


def _read_text(path: str) -> Optional[str]:
    try:
        with open(path, "rb") as f:
            return f.read().decode("utf-8", errors="replace")
    except FileNotFoundError:
        return None


def local_matcher(root: str) -> Matcher:
    """What a sync of the local directory root skips before the scan adds the
    nested ignore files. In a Git repository that is what Git skips there too:
    the user's and the repository's own exclude lists and the ignore files of
    every directory above root, up to the repository's top."""
    root = os.path.realpath(root)
    found: List[_FoundPattern] = []
    repo = find_repo(root)
    fold = repo is not None and git_config(root, "bool", "core.ignorecase") == "true"

    def add(file: Optional[str], below: Sequence[str] = ()) -> None:
        # A missing file, or one that is no regular file, adds none; one that
        # cannot be read is an error, for it may name a secret.
        data = _read_text(file) if file and os.path.isfile(file) else None
        if data is not None:
            found.extend((p, list(below)) for p in _read_patterns(".", data, fold))

    if repo:
        add(git_excludes_file(root, repo.top), repo.inside)
        add(os.path.join(repo.git_dir, "info", "exclude"), repo.inside)
        for i in range(len(repo.inside)):
            for name in _IGNORE_FILES:
                add(os.path.join(repo.top, *repo.inside[:i], name), repo.inside[i:])
    for name in _IGNORE_FILES:
        add(os.path.join(root, name))
    m = Matcher(list(DEFAULT_IGNORE) + _lines_beneath(found, len(repo.inside) if repo else 0))
    m.fold = fold
    return m


# ---- Manifests --------------------------------------------------------------


def _hash_file(path: str) -> str:
    h = hashlib.sha256()
    with open(path, "rb") as f:
        while chunk := f.read(1 << 20):
            h.update(chunk)
    return h.hexdigest()


def syncable_remote_entry(e: "Entry", matcher: Union[Matcher, WalkMatcher]) -> bool:
    """Whether an entry the sandbox's manifest lists may be planned on: a valid
    path the matcher keeps (never .git or a staging name), naming a file or
    link with a valid hash. The sandbox is not trusted to have applied the
    patterns, so a pull never writes a path a local scan would skip."""
    if not isinstance(e.path, str) or not isinstance(e.hash, str):
        return False
    if not valid_path(e.path) or not valid_hash(e.hash) or e.type not in ("file", "symlink"):
        return False
    return not matcher.ignored(e.path, False)


class HashCache(Protocol):
    """Hashes of files whose stat has not changed, so a rescan reads only what did."""

    def get(self, rel: str, st: os.stat_result) -> Optional[str]: ...

    def put(self, rel: str, st: os.stat_result, digest: str) -> None: ...


#: Files hashed at once.
_HASH_WORKERS = 8


@dataclass(frozen=True)
class Skipped:
    """A path a sync leaves out although no rule skips it, and why."""

    path: str
    reason: str


SKIPPED_NAME = "its name holds a line break or is not UTF-8"
SKIPPED_LINK = "it is a link, which this Windows account may not make; turn on Developer Mode"
SKIPPED_UNREADABLE = "it cannot be read"


class Unreadable:
    """pkg/wsync's Unreadable: the paths a scan could not read; a directory
    stands for everything beneath it."""

    def __init__(self, skipped: Iterable[Skipped]) -> None:
        self._paths = {s.path for s in skipped if s.reason == SKIPPED_UNREADABLE}

    def has(self, p: str) -> bool:
        """Whether p, or a directory it is in, could not be read."""
        if not self._paths:
            return False
        parts = p.split("/")
        return any("/".join(parts[:i]) in self._paths for i in range(1, len(parts) + 1))

    def hold(self, base: Index, local: Index, remote: Index) -> int:
        """Plans these paths as they were after the last sync, on both sides:
        nothing happens to them, and the next record still has them, so that
        once they can be read again a sync knows which side changed them. It
        answers how many files that are."""
        held = [p for p in base if self.has(p)]
        for p in held:
            local[p] = remote[p] = base[p]
        return len(held)

    def exclude(self, matcher: Matcher) -> None:
        """The matcher skips these paths from now on."""
        paths = sorted(self._paths)
        try:
            matcher.add(["/" + _escape_line(p) for p in paths])
        except ValueError as err:
            raise ValueError(
                f"{len(paths)} files or directories cannot be read, such as {', '.join(paths[:3])}; "
                f"make them readable, or name them or their directory in .gregaleignore: {err}"
            ) from err


class _ClosedDir(Exception):
    """A directory in which nothing can be read."""


def _read_nested_ignore(full: str, rel: str) -> Optional[str]:
    """An ignore file below the root. One that is missing or a directory is
    skipped, as Git does. One that cannot be read is an error, as for the
    root's: it may name a secret, which would then be sent."""
    try:
        return _read_text(full)
    except PermissionError as err:
        try:
            os.lstat(full)
        except PermissionError:
            raise _ClosedDir from None
        except OSError:
            return None
        if os.path.isdir(full):  # what opening a directory raises on Windows
            return None
        raise PermissionError(err.errno, "it cannot be read, and a file it names could be sent by mistake; make it readable", rel) from err
    except OSError:
        return None


def _hash_pending(pending: List[Tuple[Entry, str, os.stat_result]], cache: Optional[HashCache], unreadable: Callable[[str], None]) -> List[Entry]:
    """Fills each entry's hash, from the cache when its stat is unchanged; a
    file removed since the walk is dropped, as is one that cannot be read."""
    read = []
    for e, full, st in pending:
        e.hash = (cache.get(e.path, st) if cache else None) or ""
        if not e.hash:
            read.append((e, full, st))

    def digest(full: str) -> Optional[str]:
        try:
            return _hash_file(full)
        except FileNotFoundError:
            return ""
        except PermissionError:
            return None

    if read:
        with ThreadPoolExecutor(_HASH_WORKERS) as pool:
            for (e, _, st), h in zip(read, pool.map(digest, [full for _, full, _ in read])):
                e.hash = h or ""
                if h is None:
                    unreadable(e.path)
                if h and cache:
                    cache.put(e.path, st, h)
    return [e for e, _, _ in pending if e.hash]


def scan(
    root: str,
    matcher: Matcher,
    max_entries: int = 0,
    max_bytes: int = 0,
    cache: Optional[HashCache] = None,
    dirs: Optional[Dirs] = None,
    skipped: Optional[List[Skipped]] = None,
) -> Tuple[List[Entry], int]:
    """The manifest of root: every file and link the matcher keeps, links not
    followed, sorted by path. Each directory's ignore files join the matcher
    as the walk reaches it (the root's own come from local_matcher). dirs, when
    given, is filled with the directories that hold nothing synced; they count
    toward max_entries. A file or directory this user may not read is left out
    and named in skipped, and the matcher skips it from then on: a side that
    only did not list it would look like it deleted it."""
    left_out: List[Skipped] = [] if skipped is None else skipped
    empty: Dirs = {} if dirs is None else dirs
    entries: List[Entry] = []
    pending: List[Tuple[Entry, str, os.stat_result]] = []
    total = 0

    def unreadable(r: str) -> None:
        left_out.append(Skipped(r, SKIPPED_UNREADABLE))
        empty.pop(r, None)
        if posixpath.dirname(r) in empty:
            empty[posixpath.dirname(r)] = True

    def walk(rel: str) -> None:
        nonlocal total
        d = root if rel == "" else os.path.join(root, *rel.split("/"))
        try:
            items = sorted(os.scandir(d), key=lambda x: x.name)
        except FileNotFoundError:
            if rel == "":
                raise
            return
        except PermissionError:
            if rel == "":
                raise
            unreadable(rel)
            return
        for it in items:
            r = it.name if rel == "" else f"{rel}/{it.name}"
            is_dir = it.is_dir(follow_symlinks=False)
            # A name with a line break could never be fetched, and one that is
            # not UTF-8 names a different path on the other side: both skip them.
            ignored = matcher.ignored_entry(r, is_dir)
            if ignored or "\n" in it.name or "\r" in it.name or _not_utf8(it.name):
                if not ignored:
                    left_out.append(Skipped(r, SKIPPED_NAME))
                if rel in empty:
                    empty[rel] = True
                continue
            if max_entries and (dirs is not None or not is_dir) and len(entries) + len(pending) + len(empty) >= max_entries:
                raise ValueError(f"the tree is over the sync limits: more than {max_entries} files")
            if is_dir:
                if dirs is not None:
                    empty.pop(rel, None)
                    empty[r] = False
                try:
                    for name in _IGNORE_FILES:
                        data = _read_nested_ignore(os.path.join(it.path, name), f"{r}/{name}")
                        if data is not None:
                            matcher.add(parse_ignore_file(r, data, fold=matcher.fold))
                except _ClosedDir:
                    unreadable(r)
                    continue
                walk(r)
                continue
            if it.is_symlink():
                try:
                    target = read_link(it.path)
                except PermissionError:
                    unreadable(r)
                    continue
                empty.pop(rel, None)
                entries.append(Entry(path=r, type="symlink", hash=hash_link(target)))
            elif it.is_file(follow_symlinks=False):
                try:
                    st = os.lstat(it.path)
                except FileNotFoundError:
                    continue  # removed while walking
                except PermissionError:
                    unreadable(r)
                    continue
                empty.pop(rel, None)
                total += st.st_size
                if max_bytes and total > max_bytes:
                    raise ValueError(f"the tree is over the sync limits: more than {max_bytes} bytes")
                pending.append((Entry(path=r, type="file", mode=stat.S_IMODE(st.st_mode) & 0o777, size=st.st_size, hash=""), it.path, st))
            elif rel in empty:
                empty[rel] = True  # a special file, which is skipped

    walk("")
    entries += _hash_pending(pending, cache, unreadable)
    entries.sort(key=lambda e: e.path)
    left_out.sort(key=lambda s: s.path)
    Unreadable(left_out).exclude(matcher)
    return entries, total


# ---- The plan ---------------------------------------------------------------


def valid_policy(direction: str, policy: str) -> None:
    if direction not in ("push", "pull", "both"):
        raise ValueError("direction must be push, pull or both")
    if policy == "keep-both":
        if direction != "both":
            raise ValueError("on_conflict keep-both needs direction both")
    elif policy not in ("fail", "local", "remote"):
        raise ValueError("on_conflict must be fail, local, remote or keep-both")


def _union(*indexes: Index) -> List[str]:
    seen: set = set()
    for idx in indexes:
        seen.update(idx.keys())
    return sorted(seen)


def plan_sync(base: Index, local: Index, remote: Index, direction: str, policy: str) -> SyncPlan:
    """pkg/wsync's PlanSync: three-way against base, the last agreed manifest."""
    plan = SyncPlan()
    can_push, can_pull = direction != "pull", direction != "push"

    def push(p: str, l: Optional[Entry], rv: str) -> None:
        plan.push.append(Op("put", p, rv, l) if l else Op("delete", p, rv))

    def pull(p: str, r: Optional[Entry], lv: str) -> None:
        plan.pull.append(Op("put", p, lv, r) if r else Op("delete", p, lv))

    for p in _union(base, local, remote):
        l, r, b = local.get(p), remote.get(p), base.get(p)
        lv, rv, bv = version(l), version(r), version(b)
        if lv == rv:
            if l is not None:
                plan.in_sync += 1
            continue
        local_changed, remote_changed = lv != bv, rv != bv
        if not local_changed and can_pull:
            pull(p, r, lv)
        elif not local_changed:
            plan.left_remote.append(p)
        elif not remote_changed and can_push:
            push(p, l, rv)
        elif not remote_changed:
            plan.left_local.append(p)
        elif policy == "local" and can_push:
            push(p, l, rv)
        elif policy == "local":
            plan.left_local.append(p)
        elif policy == "remote" and can_pull:
            pull(p, r, lv)
        elif policy == "remote":
            plan.left_remote.append(p)
        elif policy == "keep-both" and l is None:
            pull(p, r, lv)
        elif policy == "keep-both" and r is None:
            push(p, l, rv)
        elif policy == "keep-both" and conflict_copy(p) not in local and conflict_copy(p) not in remote:
            push(p, l, rv)
            plan.keep_both.append(p)
            assert r is not None
            copy = Entry(path=conflict_copy(p), type=r.type, hash=r.hash, mode=r.mode, size=r.size)
            plan.push.append(Op("put", copy.path, ABSENT, copy))
        elif policy == "keep-both" and conflict_copy(p) not in remote and version(local.get(conflict_copy(p))) == rv:
            # An earlier keep-both pulled the copy here and stopped before its
            # push: the copy pushes as a local addition; only the path is left.
            push(p, l, rv)
        else:
            plan.conflicts.append(Conflict(p, lv, rv, bv))
    return plan


@dataclass(frozen=True)
class Selected:
    """One path a sync may change: a file, or a directory with everything
    under it. version is the sandbox's version of the file that was reviewed."""

    path: str
    version: Optional[str] = None


def _picks(only: Sequence[Selected], p: str) -> bool:
    def under(q: str) -> bool:
        return any(o.path == "." or q == o.path or q.startswith(o.path + "/") for o in only)

    return under(p) or (p.endswith(CONFLICT_COPY_SUFFIX) and under(p[: -len(CONFLICT_COPY_SUFFIX)]))


def narrow(only: Optional[Sequence[Selected]], base: Index, local: Index, remote: Index) -> Tuple[Index, Index, List[str]]:
    """pkg/wsync's Selection.Narrow: every path not picked is as it was after
    the last sync, on both sides. The third answer is those that changed."""
    if only is None:
        return local, remote, []
    here: Index = {}
    there: Index = {}
    left_out: List[str] = []
    for p in _union(base, local, remote):
        picked = _picks(only, p)
        l, r = (local.get(p), remote.get(p)) if picked else (base.get(p), base.get(p))
        if l is not None:
            here[p] = l
        if r is not None:
            there[p] = r
        if not picked and version(local.get(p)) != version(remote.get(p)):
            left_out.append(p)
    return here, there, left_out


#: The most files a sync loses on one side unasked (pkg/wsync's BulkDeleteMax).
BULK_DELETE_MAX = 50
#: The most of the agreed tree it loses unasked, once it loses BULK_DELETE_MIN files.
BULK_DELETE_PERCENT = 25
BULK_DELETE_MIN = 10


@dataclass
class BulkDelete:
    """One side's deletes, over the limit."""

    side: str  # "push": files in the sandbox; "pull": local ones
    #: Deletes whose contents the sync writes nowhere else on that side.
    lost: int
    #: Files both sides last agreed on.
    of: int
    #: Every delete planned on that side, moved files included.
    paths: List[str]


def bulk_deletes(plan: SyncPlan, base: Index) -> List[BulkDelete]:
    """pkg/wsync's BulkDeletes: the sides whose deletes are over the limit."""
    out = []
    for side, ops in (("pull", plan.pull), ("push", plan.push)):
        written = {version(op.entry) for op in ops if op.kind == "put"}
        deletes = [op for op in ops if op.kind == "delete"]
        lost = sum(1 for op in deletes if op.base not in written)
        if lost > BULK_DELETE_MAX or (lost >= BULK_DELETE_MIN and lost * 100 > len(base) * BULK_DELETE_PERCENT):
            out.append(BulkDelete(side, lost, len(base), [op.path for op in deletes]))
    return out


def next_base(plan: SyncPlan, base: Index, local: Index, remote: Index) -> Index:
    """pkg/wsync's NextBase: what both sides agree on once the plan applied."""
    pushed = {op.path for op in plan.push}
    pulled = {op.path for op in plan.pull}
    nxt: Index = {}
    for p in _union(base, local, remote):
        l, r = local.get(p), remote.get(p)
        if p in pushed or version(l) == version(r):
            now = l
        elif p in pulled:
            now = r
        else:
            now = base.get(p)
        if now is not None:
            nxt[p] = now
    for op in plan.push:
        if op.kind == "put" and op.entry is not None:
            nxt[op.path] = op.entry
    return nxt


# ---- The apply stream -------------------------------------------------------

_PAX_OP = "GREGALE.sync.op"
_PAX_BASE = "GREGALE.sync.base"
_PAX_HASH = "GREGALE.sync.hash"
_PAX_CHUNKED = "GREGALE.sync.chunked"
_PAX_SIZE = "GREGALE.sync.size"
#: The largest chunk (chunks.py).
CHUNK_MAX = 256 << 10


def write_stream(root: str, ops: List[Op], dirs: Sequence[Tuple[str, str]] = ()) -> bytes:
    """The push's ops as an apply stream, reading put files and links under
    root. Each op carries its base, so the sandbox refuses a change over a
    newer one. dirs are the empty directories to make and remove, as (op,
    path), which follow and carry no base."""
    raw = io.BytesIO()
    with tarfile.open(fileobj=raw, mode="w", format=tarfile.PAX_FORMAT, encoding="utf-8") as tw:
        for op in ops:
            records = {_PAX_OP: op.kind, _PAX_BASE: op.base}
            ti = tarfile.TarInfo(op.path)
            ti.mtime = 0
            ti.uname = ti.gname = ""
            if op.kind == "delete":
                ti.type, ti.mode, ti.size, ti.pax_headers = tarfile.REGTYPE, 0o644, 0, records
                tw.addfile(ti)
                continue
            e = op.entry
            assert e is not None
            full = os.path.join(root, *op.path.split("/"))
            if e.type == "symlink":
                target = read_link(full)
                if hash_link(target) != e.hash:
                    raise ValueError(f"{op.path} changed while syncing; run the sync again")
                ti.type, ti.mode, ti.linkname, ti.pax_headers = tarfile.SYMTYPE, 0o777, target, records
                tw.addfile(ti)
                continue
            if op.chunks is not None:
                listed = "".join(f"{c.hash} {c.size}\n" for c in op.chunks).encode()
                records.update({_PAX_HASH: e.hash, _PAX_CHUNKED: "1", _PAX_SIZE: str(e.size)})
                ti.type, ti.mode, ti.size, ti.pax_headers = tarfile.REGTYPE, (e.mode or 0o644) & 0o777, len(listed), records
                tw.addfile(ti, io.BytesIO(listed))
                continue
            with open(full, "rb") as f:
                data = f.read()
            if len(data) != e.size or hashlib.sha256(data).hexdigest() != e.hash:
                raise ValueError(f"{op.path} changed while syncing; run the sync again")
            records[_PAX_HASH] = e.hash
            ti.type, ti.mode, ti.size, ti.pax_headers = tarfile.REGTYPE, (e.mode or 0o644) & 0o777, len(data), records
            tw.addfile(ti, io.BytesIO(data))
        for kind, p in dirs:
            ti = tarfile.TarInfo(p)
            ti.type, ti.mode, ti.pax_headers = tarfile.DIRTYPE, 0o755, {_PAX_OP: kind}
            tw.addfile(ti)
    return gzip.compress(raw.getvalue(), compresslevel=1, mtime=0)


@dataclass
class StreamOp:
    """One op of an apply stream."""

    kind: str
    path: str
    mode: int = 0
    size: int = 0
    type: str = ""
    hash: str = ""
    target: str = ""
    base: Optional[str] = None
    force: bool = False
    data: bytes = b""
    #: A local file holding the contents, in place of data.
    source: str = ""
    #: A file sent as its chunk list; data is empty until its chunks are here.
    chunks: Optional[List[ChunkRef]] = None


def stream_op_version(op: StreamOp) -> str:
    """The version an op leaves at its path."""
    if op.kind == "delete":
        return ABSENT
    return version(Entry(path=op.path, type=op.type, mode=op.mode, hash=hash_link(op.target) if op.type == "symlink" else op.hash))


def gunzip(data: bytes, max_bytes: int) -> bytes:
    d = zlib.decompressobj(16 + zlib.MAX_WBITS)
    limit = max_bytes + (64 << 20)
    try:
        out = d.decompress(data, limit + 1)
    except zlib.error as err:
        raise ValueError("not a valid sync stream: not gzip") from err
    if len(out) > limit or d.unconsumed_tail:
        raise ValueError("not a valid sync stream: over the transfer limit")
    return out


def _parse_chunk_list(data: bytes) -> Optional[List[ChunkRef]]:
    """A chunked file's body: "hash size" per line."""
    out = []
    for line in data.decode("ascii", "replace").split("\n"):
        if line == "":
            continue
        m = re.fullmatch(r"([0-9a-f]{64}) ([1-9][0-9]{0,6})", line)
        if m is None or int(m[2]) > CHUNK_MAX:
            return None
        out.append(ChunkRef(m[1], int(m[2])))
    return out


def read_stream(data: bytes, max_bytes: int = sys.maxsize >> 8) -> List[StreamOp]:
    """Reads an apply stream (gzip tar) as pkg/wsync's StreamReader does."""

    def bad(msg: str) -> ValueError:
        return ValueError(f"not a valid sync stream: {msg}")

    tar = gunzip(data, max_bytes)
    ops: List[StreamOp] = []
    total = 0
    try:
        tr = tarfile.open(fileobj=io.BytesIO(tar), mode="r:", encoding="utf-8", errors="strict")
    except tarfile.TarError as err:
        raise bad("not a tar stream") from err
    with tr:
        try:
            members = list(tr)
        except tarfile.TarError as err:
            raise bad(str(err)) from err
        for m in members:
            name = m.pax_headers.get("path", m.name)
            if name.startswith("./"):
                name = name[2:]
            if not valid_path(name):
                raise bad(f"entry {json.dumps(name)} leaves the sync root")
            kind = m.pax_headers.get(_PAX_OP)
            base = m.pax_headers.get(_PAX_BASE)
            if base is not None and not valid_version(base):
                raise bad(f"{name}: base {json.dumps(base)} is not a version")
            op = StreamOp(kind=kind or "", path=name, base=base, force=base is None)
            if kind == "delete":
                if m.type not in (tarfile.REGTYPE, tarfile.AREGTYPE) or m.size != 0:
                    raise bad(f"{name}: a delete carries no contents")
            elif kind == "put":
                if m.type in (tarfile.REGTYPE, tarfile.AREGTYPE):
                    op.type, op.size, op.mode = "file", m.size, m.mode & 0o777
                    op.hash = m.pax_headers.get(_PAX_HASH, "")
                    if not valid_hash(op.hash):
                        raise bad(f"{name}: a file needs its content hash")
                    f = tr.extractfile(m)
                    op.data = f.read() if f else b""
                    if len(op.data) != m.size:
                        raise bad("cut short")
                    if m.pax_headers.get(_PAX_CHUNKED) == "1":
                        op.chunks, op.data = _parse_chunk_list(op.data), b""
                        size = m.pax_headers.get(_PAX_SIZE, "")
                        if op.chunks is None or str(sum(c.size for c in op.chunks)) != size:
                            raise bad(f"{name}: a bad chunk list")
                        op.size = int(size)
                    total += op.size
                    if total > max_bytes:
                        raise ValueError(f"the changed files are over {max_bytes} bytes; sync a smaller directory or use the gregale CLI, which streams them")
                elif m.type == tarfile.SYMTYPE:
                    op.type, op.target = "symlink", m.linkname
                    if op.target == "" or "\0" in op.target or len(op.target.encode()) > 4096:
                        raise bad(f"{name}: a link needs a target")
                else:
                    raise bad(f"{name}: only files and links are synced")
            else:
                raise bad(f"{name}: unknown op {json.dumps(kind)}")
            ops.append(op)
    return ops


# ---- The local side of a pull -----------------------------------------------


def _current_entry(full: str, rel: str) -> Union[Entry, str, None]:
    """What a path holds now: nothing, "dir" (or a special file), or a file or link."""
    try:
        st = os.lstat(full)
    except (FileNotFoundError, NotADirectoryError):
        return None
    if stat.S_ISLNK(st.st_mode):
        return Entry(path=rel, type="symlink", hash=hash_link(read_link(full)))
    if stat.S_ISREG(st.st_mode):
        return Entry(path=rel, type="file", mode=st.st_mode & 0o777, size=st.st_size, hash=_hash_file(full))
    return "dir"


def refuse_linked_parents(root: str, rel: str, deleted: Optional[Set[str]] = None) -> None:
    """Refuses a path whose parent directories include a link: a write must
    not leave root. A link or file the pull deletes ends the check, as a
    missing component does: it is gone before any put commits."""
    at = root
    parts = rel.split("/")[:-1]
    for i, part in enumerate(parts):
        at = os.path.join(at, part)
        try:
            st = os.lstat(at)
        except FileNotFoundError:
            return
        if not stat.S_ISDIR(st.st_mode) and deleted and "/".join(parts[: i + 1]) in deleted:
            return
        if stat.S_ISLNK(st.st_mode):
            raise ValueError(f"{rel} is outside the synced directory: {part} is a link")


def _remove_empty_tree(d: str) -> None:
    """Removes a directory holding only (empty) directories, deepest first."""
    try:
        entries = list(os.scandir(d))
    except FileNotFoundError:
        return  # pruned with the deletes
    for e in entries:
        if not e.is_dir(follow_symlinks=False):
            raise ValueError(f"{d} gained a file during the sync; run the sync again")
        _remove_empty_tree(e.path)
    os.rmdir(d)


def _files_under(root: str, rel: str) -> List[str]:
    """Every file and link under the directory rel (root-relative, slash-separated)."""
    out: List[str] = []
    for d in os.scandir(os.path.join(root, *rel.split("/"))):
        child = f"{rel}/{d.name}"
        if d.is_dir(follow_symlinks=False):
            out.extend(_files_under(root, child))
        else:
            out.append(child)
    return out


def _link_stays_inside(rel: str, target: str) -> bool:
    if target.startswith("/") or re.match(r"^([A-Za-z]:|\\\\)", target):
        return False
    joined = posixpath.normpath(posixpath.join(posixpath.dirname(rel), target))
    return joined != ".." and not joined.startswith("../")


def _link_climbs_through_link(root: str, rel: str, target: str, links: Set[str], deleted: Set[str]) -> bool:
    """Reports whether a link at rel reaches target through another link and
    then climbs with "..". _link_stays_inside checks the target as text, but
    the kernel resolves ".." from where a link it passed through points, so
    a/l1 -> ../.. and l2 -> a/l1/../.. each look inside while l2 leaves the
    tree. Links the pull writes are themselves confined; links the tree
    already holds count too, unless the pull deletes them."""
    at = posixpath.dirname(rel)
    passed = False
    for c in target.split("/"):
        if c in ("", "."):
            continue
        if c == "..":
            if passed:
                return True
            at = posixpath.dirname(at)
            continue
        at = f"{at}/{c}" if at else c
        if at in links:
            passed = True
        elif at not in deleted:
            try:
                if stat.S_ISLNK(os.lstat(os.path.join(root, *at.split("/"))).st_mode):
                    passed = True
            except OSError:
                pass
    return False


def _parents(paths: Iterable[str]) -> Set[str]:
    """Every directory above paths."""
    out: Set[str] = set()
    for p in paths:
        p = posixpath.dirname(p)
        while p and p not in out:
            out.add(p)
            p = posixpath.dirname(p)
    return out


def _links_to_dir(root: str, dest: str, links: Dict[str, str], files: Set[str], dirs: Set[str]) -> bool:
    """Whether the link the pull makes at dest leads to a directory, counting
    what else the pull writes: links by target, files, and the dirs above."""
    target, seen = links[dest], {dest}
    while True:
        at = posixpath.normpath(posixpath.join(posixpath.dirname(dest), target))
        if at in dirs or at in files:
            return at in dirs
        if at not in links:
            return os.path.isdir(os.path.join(root, *dest.split("/")[:-1], target))
        if at in seen:
            return False
        seen.add(at)
        dest, target = at, links[at]


@dataclass
class Replaced:
    """A local file or link a pull replaces or deletes, and the version it leaves there."""

    entry: Entry
    now: str


@dataclass
class ApplyResult:
    applied: bool = False
    written: int = 0
    deleted: int = 0
    bytes: int = 0
    conflicts: List[Conflict] = field(default_factory=list)


def _held_name(root: str, rel: str) -> str:
    """The name the filesystem holds the existing rel under, which is another
    one where letter case or the way an accent is written does not tell names
    apart (macOS and Windows by default)."""
    held = ""
    for part in rel.split("/"):
        held = posixpath.join(held, _held_part(os.path.join(root, held), part))
    return held


def _alike(name: str) -> str:
    return unicodedata.normalize("NFC", name).casefold()


def _held_part(d: str, part: str) -> str:
    """_held_name for the entry part of d. Two entries can be one file (hard
    links), so the name must be alike too."""
    names = os.listdir(d)
    if part in names:
        return part
    want = os.lstat(os.path.join(d, part))
    for other in names:
        if _alike(other) != _alike(part):
            continue
        try:
            if os.path.samestat(os.lstat(os.path.join(d, other)), want):
                return other
        except FileNotFoundError:
            pass
    return part


def _rename_held_dirs(root: str, staging: str, dests: List[str], deleted: Set[str]) -> None:
    """Gives a directory whose files the pull moves to the same name in
    another letter case that name. The deletes leave it when it also holds
    files a sync skips, and the files would land in it under its old name,
    which the next sync would take for a rename back."""
    left = set()
    for p in deleted:
        parent = posixpath.dirname(p)
        while parent:
            left.add(parent)
            parent = posixpath.dirname(parent)
    if not left or not _case_insensitive(staging):
        return
    was = {"": ""}  # the name each directory seen had
    for dest in dests:
        at = ""
        for part in dest.split("/")[:-1]:
            nxt = posixpath.join(at, part)
            if nxt not in was:
                full = os.path.join(root, nxt)
                if os.path.islink(full) or not os.path.isdir(full):
                    break
                held = _held_part(os.path.join(root, at), part)
                old = posixpath.join(was[at], held)
                if held != part and old in left:
                    os.rename(os.path.join(root, at, held), full)
                was[nxt] = old
            at = nxt


def _case_insensitive(d: str) -> bool:
    """Whether the filesystem holding d opens a name in another letter case
    as the same file."""
    probe = os.path.join(d, "case-probe")
    open(probe, "w").close()
    try:
        return os.path.lexists(os.path.join(d, "CASE-PROBE"))
    finally:
        os.remove(probe)


def apply_pull(
    root: str,
    ops: List[StreamOp],
    want: Dict[str, str],
    expect: Dict[str, str],
    rename: Dict[str, str],
    deletes: Optional[List[Op]] = None,
    *,
    preserve: Optional[Callable[[List[Replaced]], None]] = None,
    force: bool = False,
    own_links: bool = False,
    make_dirs: Sequence[str] = (),
) -> ApplyResult:
    """Applies a fetched stream and the plan's pulled deletes to root
    together, the way the sandbox applies a push: everything staged first,
    every destination checked against the version the plan saw (expect, or a
    delete's base), then the deletes, then one rename per file. Doing both at
    once lets a file replace a directory the deletes empty, and a directory
    replace a file they remove. want are the versions the plan expects from
    the sandbox; anything else means it changed. preserve sees every file
    about to be replaced or deleted once nothing else can stop the pull. An
    undo puts back this machine's own files: force skips the destination
    checks, and own_links allows links that leave the directory. make_dirs are
    the empty directories to be made after the pull, which a link may lead to."""
    want = dict(want)
    targets = {rename.get(op.path, op.path): op.target for op in ops if op.type == "symlink"}
    files = {rename.get(op.path, op.path) for op in ops if op.type != "symlink"}
    above = _parents([*targets, *files, *(f"{d}/." for d in make_dirs)])
    deletes = deletes or []
    deleted = {op.path for op in deletes}
    staging = os.path.join(root, STAGING_PREFIX + str(uuid.uuid4()))
    staged: List[Tuple[str, str, StreamOp]] = []
    res = ApplyResult()
    os.mkdir(staging, 0o700)
    try:
        for i, op in enumerate(ops):
            v = want.pop(op.path, None)
            if v is None:
                raise ValueError(f"the sandbox sent {op.path}, which was not asked for")
            if stream_op_version(op) != v:
                raise ValueError(f"{op.path}: the sandbox changed while syncing; run the sync again")
            dest = rename.get(op.path, op.path)
            tmp = os.path.join(staging, str(i))
            if op.type == "symlink":
                if not own_links and not _link_stays_inside(dest, op.target):
                    raise ValueError(f"{dest}: the link points outside the synced directory")
                make_link(op.target, tmp, _links_to_dir(root, dest, targets, files, above))
            else:
                if (_hash_file(op.source) if op.source else hashlib.sha256(op.data).hexdigest()) != op.hash:
                    raise ValueError(f"{op.path} did not arrive as sent; run the sync again")
                # Only the executable bit is synced; the rest of the sandbox's mode stays there.
                mode = 0o755 if (op.mode or 0) & 0o111 else 0o644
                if op.source:
                    shutil.copyfile(op.source, tmp)
                else:
                    fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_EXCL, mode)
                    with os.fdopen(fd, "wb") as f:
                        f.write(op.data)
                os.chmod(tmp, mode)
                res.bytes += op.size if op.source else len(op.data)
            staged.append((dest, tmp, op))
        if want:
            raise ValueError("the sandbox did not send every file asked for: the sandbox changed while syncing; run the sync again")
        # A path beneath another the same pull writes would be written through it, were it a link.
        dests = {dest for dest, _, _ in staged}
        for dest, _, _ in staged:
            parent = posixpath.dirname(dest)
            while parent:
                if parent in dests:
                    raise ValueError(f"{dest} is beneath {parent}, which the same sync writes as a file or link")
                parent = posixpath.dirname(parent)
        # Two paths differing only in letter case land on one file where the
        # filesystem cannot hold them apart (macOS, Windows), and the next sync
        # would push it over the sandbox's other one.
        folded: Dict[str, str] = {}
        for dest, _, _ in staged:
            p = dest
            while p:
                other = folded.get(p.lower())
                if other is not None and other != p and _case_insensitive(staging):
                    raise ValueError(f"{other} and {p} differ only in letter case, which this filesystem cannot hold apart; rename one")
                folded[p.lower()] = p
                p = posixpath.dirname(p)
        links = {dest for dest, _, op in staged if op.type == "symlink"}
        for dest, _, op in staged:
            if not own_links and op.type == "symlink" and _link_climbs_through_link(root, dest, op.target, links, deleted):
                raise ValueError(f"{dest}: the link climbs out of another link, which a sync does not take")
        replaced: List[Replaced] = []
        for d in deletes:
            refuse_linked_parents(root, d.path, deleted)
            held = _current_entry(os.path.join(root, *d.path.split("/")), d.path)
            if isinstance(held, Entry):
                recall_exec(held, d.base.endswith(":x"))
            cur = held if isinstance(held, str) else version(held)
            if isinstance(held, Entry):
                replaced.append(Replaced(held, ABSENT))
            if cur != d.base:
                res.conflicts.append(Conflict(d.path, "directory" if cur == "dir" else cur, ABSENT, d.base))
        emptied: List[str] = []
        for dest, _, op in staged:
            refuse_linked_parents(root, dest, deleted)
            held = _current_entry(os.path.join(root, *dest.split("/")), dest)
            if isinstance(held, Entry):
                recall_exec(held, expect.get(dest, ABSENT).endswith(":x"))
            if isinstance(held, Entry) and not force and expect.get(dest, ABSENT) == ABSENT:
                name = _held_name(root, dest)
                if name != dest and name not in deleted:
                    raise ValueError(f"{name} and {dest} have names this filesystem cannot hold apart (letter case or accents); rename one")
                if name != dest:
                    # A rename to another letter case: the file found here is
                    # the one this pull deletes under its old name.
                    held = None
            cur = held if isinstance(held, str) else version(held)
            now = stream_op_version(op)
            if isinstance(held, Entry) and cur != now:
                replaced.append(Replaced(held, now))
            if cur == "dir":
                # A directory replaced by a file: it counts as absent when the
                # pull deletes everything in it, which leaves it empty and pruned.
                if any(f not in deleted for f in _files_under(root, dest)):
                    raise ValueError(f"{dest} is a directory holding files the sync does not track; move them to sync the file {dest}")
                emptied.append(dest)
                cur = ABSENT
            exp = expect.get(dest, ABSENT)
            if not force and cur != exp:
                res.conflicts.append(Conflict(dest, cur, now, exp))
        if res.conflicts:
            return res
        if preserve:
            preserve(replaced)
        for d in deletes:
            full = os.path.join(root, *d.path.split("/"))
            try:
                os.remove(full)
            except FileNotFoundError:
                pass
            res.deleted += 1
            # Prune the directories the delete emptied, as git leaves none.
            parent = os.path.dirname(full)
            while len(parent) > len(root) and parent.startswith(root):
                try:
                    os.rmdir(parent)
                except OSError:
                    break
                parent = os.path.dirname(parent)
        # What is left of a directory a file replaces is empty directories.
        for d in emptied:
            _remove_empty_tree(os.path.join(root, *d.split("/")))
        _rename_held_dirs(root, staging, [dest for dest, _, _ in staged], deleted)
        for dest, tmp, op in staged:
            full = os.path.join(root, *dest.split("/"))
            os.makedirs(os.path.dirname(full), exist_ok=True)
            if os.name == "nt" and os.path.lexists(full) and (op.type == "symlink" or os.path.islink(full)):
                os.remove(full)  # a rename there replaces no link to a directory
            os.replace(tmp, full)
            res.written += 1
        res.applied = True
        return res
    finally:
        shutil.rmtree(staging, ignore_errors=True)


def apply_deletes(root: str, ops: List[Op]) -> ApplyResult:
    """Deletes the plan's pulled deletes, each only if the path still holds the version the plan saw."""
    return apply_pull(root, [], {}, {}, {}, ops)


# ---- The base both sides agreed on ------------------------------------------


def user_cache_dir() -> str:
    """Go's os.UserCacheDir."""
    if sys.platform == "darwin":
        return os.path.join(os.path.expanduser("~"), "Library", "Caches")
    if sys.platform == "win32":
        d = os.environ.get("LocalAppData")
        if not d:
            raise OSError("%LocalAppData% is not set")
        return d
    xdg = os.environ.get("XDG_CACHE_HOME")
    return xdg if xdg and os.path.isabs(xdg) else os.path.join(os.path.expanduser("~"), ".cache")


def base_path(state_dir: str, sandbox_id: str, local: str, rel: str) -> str:
    """The base file of one local directory and one sandbox directory, shared with the gregale CLI."""
    s = hashlib.sha256(f"{sandbox_id}\0{local}\0{rel}".encode()).hexdigest()
    return os.path.join(state_dir, s[:32] + ".json")


@dataclass
class Sending:
    """What syncs pushed since the last one known to have ended well, kept in
    the record from before each push starts. A push whose answer is lost may
    still have been applied, or be applied later; without this the next sync
    would take its own files for changes made in the sandbox."""

    #: A path may be here more than once, with each version sent.
    puts: List[Entry] = field(default_factory=list)
    deletes: List[str] = field(default_factory=list)
    #: The empty directories made or removed.
    dirs: List[str] = field(default_factory=list)

    def plus(self, plan: SyncPlan, dirs: Iterable[str]) -> "Sending":
        """This and what a sync is about to push."""
        puts = {(e.path, version(e)): e for e in self.puts}
        for op in plan.push:
            if op.entry is not None:
                puts.setdefault((op.path, version(op.entry)), op.entry)
        deletes = {*self.deletes, *(op.path for op in plan.push if op.entry is None)}
        return Sending(list(puts.values()), sorted(deletes), sorted({*self.dirs, *dirs}))

    def landed(self, base: Index, base_dirs: List[str], remote: Index, remote_dirs: Optional[Dirs]) -> List[str]:
        """Puts into base what the sandbox holds of it; what did not arrive,
        or changed there afterwards, keeps its old base. Answers base_dirs
        with its directories as the sandbox has them now; remote_dirs is None
        when it lists none."""
        for e in self.puts:
            if e.path in remote and version(remote[e.path]) == version(e):
                base[e.path] = e
        for p in self.deletes:
            if p not in remote:
                base.pop(p, None)
        if remote_dirs is None:
            return base_dirs
        return sorted({d for d in base_dirs if d not in self.dirs} | {d for d in self.dirs if d in remote_dirs})


@dataclass
class Agreed:
    """The record of a sync."""

    base: Index = field(default_factory=dict)
    dirs: List[str] = field(default_factory=list)
    git_head: Optional[str] = None
    #: When it was saved, in Unix milliseconds.
    synced_at: int = 0
    #: What was pushed since the last sync known to have ended well.
    sending: Sending = field(default_factory=Sending)
    #: Names the record whose kept contents (Bases) this one's entries still
    #: need: the session's source, until a sync ended well and kept its own.
    bases_from: Optional[str] = None


def record_name(file: Optional[str]) -> Optional[str]:
    """The name of the record at file, for another to say it needs the
    contents beside it; None for none."""
    return os.path.basename(file).removesuffix(".json") if file else None


def load_base(file: str, sandbox_id: str, local: str, rel: str) -> Optional[Agreed]:
    """The pair's record, or None when it was never synced here."""
    try:
        with open(file, "rb") as f:
            b = json.loads(f.read())
        if b.get("version") != 1 or b.get("sandbox_id") != sandbox_id or b.get("local") != local or b.get("remote") != rel:
            return None
        entries = new_index(Entry.from_json(e) for e in b.get("entries") or [])
        s = b.get("sending") or {}
        sending = Sending([Entry.from_json(e) for e in s.get("puts") or []], list(s.get("deletes") or []), list(s.get("dirs") or []))
        return Agreed(entries, list(b.get("dirs") or []), b.get("git_head") or None, int(b.get("synced_at_ms") or 0), sending, record_name(b.get("bases_from")))
    except (OSError, ValueError, KeyError, TypeError, AttributeError):
        return None


def save_base(
    file: str,
    sandbox_id: str,
    local: str,
    rel: str,
    entries: List[Entry],
    dirs: List[str],
    git_head: Optional[str],
    sending: Optional[Sending] = None,
    bases_from: Optional[str] = None,
) -> None:
    """Saves the pair's record. local_id, by which the CLI knows a directory
    that was moved, is kept from the one before."""
    d = os.path.dirname(file)
    os.makedirs(d, mode=0o700, exist_ok=True)
    body: Dict[str, object] = {"version": 1, "sandbox_id": sandbox_id, "local": local, "remote": rel, "entries": [e.to_json() for e in entries]}
    if dirs:
        body["dirs"] = dirs
    if git_head:
        body["git_head"] = git_head
    if sending is not None:
        body["sending"] = {"puts": [e.to_json() for e in sending.puts], "deletes": sending.deletes, "dirs": sending.dirs}
    if bases_from:
        body["bases_from"] = bases_from
    try:
        with open(file, "rb") as old:
            local_id = json.loads(old.read()).get("local_id")
        if isinstance(local_id, str):
            body["local_id"] = local_id
    except (OSError, ValueError, AttributeError):
        pass
    body["synced_at_ms"] = int(time.time() * 1000)
    tmp = os.path.join(d, f".sync-{uuid.uuid4()}")
    fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    with os.fdopen(fd, "w") as f:
        f.write(json.dumps(body, separators=(",", ":")))
    os.replace(tmp, file)


def workspace_rel(to: Optional[str]) -> str:
    """A sandbox path as a /workspace-relative directory, as the CLI's --to reads it."""
    if not to:
        return "."
    p = to
    if p.startswith("/"):
        clean = posixpath.normpath(p).rstrip("/") or "/"
        if clean != "/workspace" and not clean.startswith("/workspace/"):
            raise ValueError("choose a directory inside /workspace")
        p = clean[len("/workspace") :].lstrip("/")
        if p == "":
            return "."
    clean = posixpath.normpath(p).rstrip("/")
    if clean == ".." or clean.startswith("../"):
        raise ValueError("choose a directory inside /workspace")
    return "." if clean in ("", ".") else clean
