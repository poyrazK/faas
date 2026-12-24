"""Sandbox.sync: keeps a local directory and a workspace directory in step
(ADR-20261218140941 slice 6).

Three-way against the base both sides last agreed on, kept in the same file
the gregale CLI uses, so the two can take turns. An edit to a large file
sends only the chunks around it (chunks.py); a sync holds up to
SYNC_MAX_TRANSFER_BYTES in memory. For trees over that, the git fast path and
watching, use `gregale sandbox session sync`. Both sides apply all or nothing: a conflict changes nothing and is
reported.
"""

from __future__ import annotations

import dataclasses
import json
import os
from dataclasses import dataclass, field
from typing import List, Optional

from . import wsync
from .chunks import ChunkCounts, pull_chunks, push_chunks
from .connection import Connection
from .errors import NotFoundException, SandboxException, SyncConflictException

#: The most files a synced tree may hold.
SYNC_MAX_ENTRIES = 1_000_000
#: The most bytes of changed files one sync holds in memory: everything it
#: pulls, and the files it pushes whole (large ones can go in chunks).
SYNC_MAX_TRANSFER_BYTES = 1 << 30


@dataclass
class SyncSide:
    written: int = 0
    deleted: int = 0
    bytes: int = 0
    #: The large files sent as chunks; None when there were none.
    chunks: Optional[ChunkCounts] = None


@dataclass
class SyncPlannedOp:
    side: str  # "push" or "pull"
    op: str  # "put" or "delete"
    path: str


@dataclass
class SyncResult:
    sandbox_id: str
    local: str
    remote: str
    direction: str
    dry_run: bool
    #: False when conflicts or held deletes stopped the sync. Nothing changed, except that a
    #: conflict met by the push comes after the pull: ``pulled`` counts what it
    #: changed locally, and those changes are kept.
    applied: bool = False
    pushed: SyncSide = field(default_factory=SyncSide)
    pulled: SyncSide = field(default_factory=SyncSide)
    in_sync: int = 0
    planned: List[SyncPlannedOp] = field(default_factory=list)
    kept_both: List[str] = field(default_factory=list)
    conflicts: List[wsync.Conflict] = field(default_factory=list)
    left_local: List[str] = field(default_factory=list)
    left_remote: List[str] = field(default_factory=list)
    #: Deletes over the limit: without ``allow_deletes`` they stop the sync
    #: before it changes anything.
    held_deletes: List[wsync.BulkDelete] = field(default_factory=list)


def _remote_manifest(conn: Connection, rel: str, matcher: wsync.Matcher) -> List[wsync.Entry]:
    try:
        res = conn.call("POST", "/files:manifest", json_body={"path": rel, "ignore": matcher.patterns}, accept="application/x-ndjson")
    except NotFoundException as err:
        if "sandbox_entry_not_found" in str(err):
            return []
        raise
    try:
        text = res.read().decode()
    finally:
        res.close()
    entries: List[wsync.Entry] = []
    ended = False
    for line in text.split("\n"):
        if not line.strip():
            continue
        d = json.loads(line)
        if "end" in d:
            ended = True
            continue
        e = wsync.Entry.from_json(d)
        if wsync.syncable_remote_entry(e, matcher):
            entries.append(e)
    if not ended:
        raise ValueError("the sandbox manifest was cut short; sync again")
    return entries


def _is_file(idx: wsync.Index, p: str) -> bool:
    e = idx.get(p)
    return e is not None and e.type == "file"


def _push(conn: Connection, rel: str, local: str, ops: List[wsync.Op], remote: wsync.Index) -> SyncSide:
    counts = push_chunks(conn, rel, local, ops, lambda p: _is_file(remote, p), SYNC_MAX_TRANSFER_BYTES)
    if sum(op.entry.size for op in ops if op.entry is not None and op.chunks is None) > SYNC_MAX_TRANSFER_BYTES:
        raise ValueError(
            f"the changed files are over {SYNC_MAX_TRANSFER_BYTES} bytes; sync a smaller directory or use the gregale CLI, which streams them"
        )
    got = conn.json("POST", "/files:sync", query={"path": rel}, body=wsync.write_stream(local, ops), content_type="application/gzip")
    return SyncSide(int(got.get("written", 0)), int(got.get("deleted", 0)), int(got.get("bytes", 0)), counts if counts.chunks else None)


def sync_workspace(
    conn: Connection,
    local_dir: str,
    *,
    to: Optional[str] = None,
    direction: str = "both",
    on_conflict: str = "fail",
    dry_run: bool = False,
    allow_deletes: bool = False,
    state_dir: Optional[str] = None,
) -> SyncResult:
    """Syncs local_dir with a directory of the session's workspace."""
    wsync.valid_policy(direction, on_conflict)
    rel = wsync.workspace_rel(to)
    local = os.path.abspath(local_dir)
    matcher = wsync.Matcher(wsync.root_ignore(local))
    scanned, _ = wsync.scan(local, matcher, max_entries=SYNC_MAX_ENTRIES)
    remote_entries = _remote_manifest(conn, rel, matcher)
    state_file = wsync.base_path(state_dir or os.path.join(wsync.user_cache_dir(), "gregale", "sync"), conn.sandbox_id, local, rel)
    base, git_head = wsync.load_base(state_file, conn.sandbox_id, local, rel)
    local_idx = wsync.new_index(scanned)
    remote_idx = wsync.new_index(remote_entries)
    plan = wsync.plan_sync(base, local_idx, remote_idx, direction, on_conflict)
    result = SyncResult(
        sandbox_id=conn.sandbox_id,
        local=local,
        remote="/workspace" if rel == "." else f"/workspace/{rel}",
        direction=direction,
        dry_run=dry_run,
        in_sync=plan.in_sync,
        planned=[SyncPlannedOp("pull", op.kind, op.path) for op in plan.pull]
        + [SyncPlannedOp("pull", "put", wsync.conflict_copy(p)) for p in plan.keep_both]
        + [SyncPlannedOp("push", op.kind, op.path) for op in plan.push],
        kept_both=plan.keep_both,
        conflicts=plan.conflicts,
        left_local=plan.left_local,
        left_remote=plan.left_remote,
        held_deletes=[] if allow_deletes else wsync.bulk_deletes(plan, base),
    )
    if plan.conflicts or result.held_deletes or dry_run:
        return result

    if plan.pull or plan.keep_both:
        puts = [op for op in plan.pull if op.kind == "put"]
        deletes = [op for op in plan.pull if op.kind == "delete"]
        want = {op.path: wsync.version(op.entry) for op in puts}
        expect = {op.path: op.base for op in puts}
        rename = {}
        for p in plan.keep_both:
            want[p] = wsync.version(remote_idx.get(p))
            rename[p] = wsync.conflict_copy(p)
            expect[wsync.conflict_copy(p)] = wsync.ABSENT
        fetch = sorted(want)
        ops: List[wsync.StreamOp] = []
        counts = ChunkCounts()
        if fetch:
            res = conn.call(
                "POST",
                "/files:fetch",
                query={"path": rel, "chunked": "true"},
                body=("\n".join(fetch) + "\n").encode(),
                content_type="text/plain",
                accept="application/gzip",
            )
            try:
                body = res.read()
            finally:
                res.close()
            ops = wsync.read_stream(body, SYNC_MAX_TRANSFER_BYTES)
            counts = pull_chunks(conn, rel, local, ops, lambda p: _is_file(local_idx, p))
        # Puts and deletes apply together, so a directory the sandbox replaced
        # with a file (or a file with a directory) converges.
        applied = wsync.apply_pull(local, ops, want, expect, rename, deletes)
        if not applied.applied:
            result.conflicts = applied.conflicts
            return result
        result.pulled = SyncSide(applied.written, applied.deleted, applied.bytes, counts if counts.chunks else None)

    if plan.push:
        try:
            try:
                result.pushed = _push(conn, rel, local, plan.push, remote_idx)
            except SandboxException as err:
                # The sandbox dropped a chunk it had (an edit there, a full
                # store): send again once.
                if "sandbox_sync_missing_chunks" not in str(err):
                    raise
                result.pushed = _push(conn, rel, local, plan.push, remote_idx)
        except SyncConflictException as err:
            if result.pulled.written + result.pulled.deleted > 0:
                # The pull already changed the local tree: keep a base that
                # records it, so the next sync does not see those paths as
                # changed on both sides.
                pulled_only = dataclasses.replace(plan, push=[])
                nxt = sorted(wsync.next_base(pulled_only, base, local_idx, remote_idx).values(), key=lambda e: e.path)
                wsync.save_base(state_file, conn.sandbox_id, local, rel, nxt, git_head)
            result.conflicts = err.conflicts
            return result

    result.applied = True
    nxt = sorted(wsync.next_base(plan, base, local_idx, remote_idx).values(), key=lambda e: e.path)
    wsync.save_base(state_file, conn.sandbox_id, local, rel, nxt, git_head)
    return result
