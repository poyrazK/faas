"""Chunked transfer for Sandbox.sync (ADR-20261218140941 slice 3, amendment 8).

A port of pkg/wsync's chunks.go. A file of CHUNK_THRESHOLD bytes or more can
travel as content-defined chunks (FastCDC), each named by its SHA-256, and
only the chunks the other side lacks are sent: the sandbox looks in its chunk
store and in the version being replaced, this side in its old copy.

Cutting runs at some 10 MB/s in Python, so a push cuts only the files the
sandbox has an older version of, where it saves most of the upload, and
sends a new file whole while the sync fits in memory.
"""

from __future__ import annotations

import hashlib
import io
import os
import stat
import tarfile
import time
from dataclasses import dataclass
from typing import Any, Callable, Dict, List, Optional, Set, Tuple

from . import wsync
from .connection import Connection
from .errors import AuthenticationException, InvalidArgumentException, NotFoundException, SyncConflictException, UnsupportedException

CHUNK_MIN = 16 << 10
CHUNK_AVG = 64 << 10
CHUNK_MAX = wsync.CHUNK_MAX
#: The smallest file sent as chunks.
CHUNK_THRESHOLD = 256 << 10

# The guest's limits on one request (pkg/sandboxproto).
_MAX_HASHES = 20_000
_MAX_SOURCES = 10_000
_MAX_CHUNKS_PER_CALL = 4096
_BATCH_BYTES = 32 << 20
_ATTEMPTS = 4

_M64 = (1 << 64) - 1


def _gear() -> Tuple[int, ...]:
    out, x = [], 0x67726567616C65  # "gregale"
    for _ in range(256):
        x = (x + 0x9E3779B97F4A7C15) & _M64
        z = x
        z = ((z ^ (z >> 30)) * 0xBF58476D1CE4E5B9) & _M64
        z = ((z ^ (z >> 27)) * 0x94D049BB133111EB) & _M64
        out.append(z ^ (z >> 31))
    return tuple(out)


_GEAR = _gear()


def cut(data: bytes) -> int:
    """The length of the next chunk at the start of data."""
    n = min(len(data), CHUNK_MAX)
    if n <= CHUNK_MIN:
        return n
    normal = min(CHUNK_AVG, n)
    gear, m, fp = _GEAR, _M64, 0
    # The masks test the hash's top 18, then 14, bits: "all zero" is "below".
    for start, end, below in ((CHUNK_MIN, normal, 1 << 46), (normal, n, 1 << 50)):
        for i, b in enumerate(data[start:end], start):
            fp = ((fp << 1) + gear[b]) & m
            if fp < below:
                return i + 1
    return n


def chunk_file(full: str) -> Tuple[List[wsync.ChunkRef], str]:
    """Cuts a file into chunks, reading it in parts, and hashes the whole of it."""
    refs: List[wsync.ChunkRef] = []
    whole = hashlib.sha256()
    buf = b""
    with open(full, "rb") as f:
        while True:
            if len(buf) < CHUNK_MAX:
                buf += f.read(CHUNK_MAX)  # a buffered read: short only at the end
            if not buf:
                return refs, whole.hexdigest()
            data = buf[: cut(buf)]
            whole.update(data)
            refs.append(wsync.ChunkRef(hashlib.sha256(data).hexdigest(), len(data)))
            buf = buf[len(data) :]


class _Changed(ValueError):
    def __init__(self, what: str) -> None:
        super().__init__(f"{what} changed while syncing; run the sync again")


@dataclass
class ChunkCounts:
    """The large files' pieces, and how many the other side already had."""

    chunks: int = 0
    transferred: int = 0
    reused: int = 0


class _Index:
    """Finds chunks in local files."""

    def __init__(self) -> None:
        self._locs: Dict[str, Tuple[str, int, int]] = {}

    def add(self, full: str, refs: List[wsync.ChunkRef]) -> None:
        off = 0
        for r in refs:
            self._locs.setdefault(r.hash, (full, off, r.size))
            off += r.size

    def read(self, h: str) -> Optional[bytes]:
        """A chunk's bytes, or None when it is unknown or its file changed."""
        loc = self._locs.get(h)
        if loc is None:
            return None
        try:
            with open(loc[0], "rb") as f:
                f.seek(loc[1])
                data = f.read(loc[2])
        except OSError:
            return None
        return data if hashlib.sha256(data).hexdigest() == h else None


# Refusals say no again; anything else (a dropped connection, a 5xx) may pass.
_REFUSALS = (_Changed, AuthenticationException, InvalidArgumentException, NotFoundException, SyncConflictException, UnsupportedException)


def _with_retries(fn: Callable[[], None]) -> None:
    for attempt in range(1, _ATTEMPTS + 1):
        try:
            return fn()
        except _REFUSALS:
            raise
        except Exception:
            if attempt == _ATTEMPTS:
                raise
        time.sleep(attempt * 0.5)


def _call(conn: Connection, sub: str, **args: Any) -> bytes:
    res = conn.call("POST", sub, **args)
    try:
        return res.read()
    finally:
        res.close()


def write_chunk_tar(chunks: List[Tuple[str, bytes]]) -> bytes:
    """Chunks as a gzip tar, each entry named by its hash (pkg/wsync WriteChunks)."""
    raw = io.BytesIO()
    with tarfile.open(fileobj=raw, mode="w:gz", format=tarfile.USTAR_FORMAT, compresslevel=1) as tw:
        for h, data in chunks:
            ti = tarfile.TarInfo(h)
            ti.size, ti.mode = len(data), 0o600
            tw.addfile(ti, io.BytesIO(data))
    return raw.getvalue()


def read_chunk_tar(data: bytes, max_chunks: int) -> List[Tuple[str, bytes]]:
    """Reads a chunk tar; the caller checks each chunk against its hash."""
    out: List[Tuple[str, bytes]] = []
    tar = wsync.gunzip(data, max_chunks * (CHUNK_MAX + 2048))
    try:
        with tarfile.open(fileobj=io.BytesIO(tar), mode="r:") as tr:
            for m in tr:
                if m.type not in (tarfile.REGTYPE, tarfile.AREGTYPE) or not wsync.valid_hash(m.name) or m.size > CHUNK_MAX or len(out) >= max_chunks:
                    raise ValueError("the sandbox sent chunks that cannot be read")
                f = tr.extractfile(m)
                out.append((m.name, f.read() if f else b""))
    except tarfile.TarError as err:
        raise ValueError("the sandbox sent chunks that cannot be read") from err
    return out


def push_chunks(conn: Connection, rel: str, root: str, ops: List[wsync.Op], replaces: Callable[[str], bool], max_whole: int) -> ChunkCounts:
    """Cuts the push's large files, setting each op's chunks, and sends the
    chunks the sandbox lacks, so the apply stream carries only their lists.
    What a stopped push sent stays in the sandbox's store for the next one.
    A sandbox from before chunks gets whole files."""
    files = [op for op in ops if op.kind == "put" and op.entry is not None and op.entry.type == "file"]
    large = [op for op in files if op.entry is not None and op.entry.size >= CHUNK_THRESHOLD]
    old = {op.path for op in large if replaces(op.path)}
    whole = sum(op.entry.size for op in files if op.entry is not None and op.path not in old)
    if whole <= max_whole:
        large = [op for op in large if op.path in old]
    index = _Index()
    sizes: Dict[str, int] = {}
    for op in large:
        full = os.path.join(root, *op.path.split("/"))
        refs, h = chunk_file(full)
        if op.entry is None or h != op.entry.hash:
            raise _Changed(op.path)
        op.chunks = refs
        index.add(full, refs)
        sizes.update((r.hash, r.size) for r in refs)
    if not sizes:
        return ChunkCounts()
    hashes = list(sizes)
    sources = [op.path for op in large if op.path in old][:_MAX_SOURCES]
    sent: Set[str] = set()

    def send() -> None:
        need: List[str] = []
        for i in range(0, len(hashes), _MAX_HASHES):
            # The sandbox keeps what it indexed: name the sources once.
            body = {"hashes": hashes[i : i + _MAX_HASHES], "sources": sources if i == 0 else []}
            need += conn.json("POST", "/files:chunks-missing", query={"path": rel}, json_body=body).get("missing") or []
        i = 0
        while i < len(need):
            batch: List[Tuple[str, bytes]] = []
            total = 0
            while i < len(need) and len(batch) < _MAX_CHUNKS_PER_CALL and (not batch or total + sizes.get(need[i], 0) <= _BATCH_BYTES):
                data = index.read(need[i])
                if data is None:
                    raise _Changed("a file")
                batch.append((need[i], data))
                total += len(data)
                i += 1
            _call(conn, "/files:chunks-put", query={"path": rel}, body=write_chunk_tar(batch), content_type="application/gzip")
            sent.update(h for h, _ in batch)

    try:
        _with_retries(send)
    except UnsupportedException:
        for op in large:
            op.chunks = None
        return ChunkCounts()
    return ChunkCounts(len(hashes), len(sent), len(hashes) - len(sent))


def pull_chunks(conn: Connection, rel: str, root: str, ops: List[wsync.StreamOp], replaces: Callable[[str], bool]) -> ChunkCounts:
    """Fills the contents of the files a chunked fetch sent as chunk lists:
    from the local copies they replace, and from the sandbox for the rest."""
    index = _Index()
    uses: Dict[str, None] = {}
    for op in ops:
        if op.chunks is None:
            continue
        uses.update((r.hash, None) for r in op.chunks)
        full = os.path.join(root, *op.path.split("/"))
        try:
            if replaces(op.path) and stat.S_ISREG(os.lstat(full).st_mode):
                index.add(full, chunk_file(full)[0])
        except OSError:
            pass  # gone or unreadable: its chunks come from the sandbox
    if not uses:
        return ChunkCounts()
    have: Dict[str, bytes] = {}
    for h in uses:
        data = index.read(h)
        if data is not None:
            have[h] = data
    reused = len(have)

    def fetch() -> None:
        while batch := [h for h in uses if h not in have][:_MAX_CHUNKS_PER_CALL]:
            body = ("\n".join(batch) + "\n").encode()
            got = _call(conn, "/files:chunks-get", query={"path": rel}, body=body, content_type="text/plain", accept="application/gzip")
            before = len(have)
            for h, data in read_chunk_tar(got, len(batch)):
                if h not in uses:
                    raise ValueError(f"the sandbox sent chunk {h}, which was not asked for")
                if hashlib.sha256(data).hexdigest() != h:
                    raise ValueError(f"chunk {h} did not arrive as sent")
                have[h] = data
            if len(have) == before:
                raise ValueError("the sandbox sent none of the chunks asked for")

    _with_retries(fetch)
    for op in ops:
        if op.chunks is not None:
            op.data = b"".join(have[r.hash] for r in op.chunks)
    return ChunkCounts(len(uses), len(uses) - reused, reused)
