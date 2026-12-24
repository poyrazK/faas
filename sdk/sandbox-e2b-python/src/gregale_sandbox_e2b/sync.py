"""Sandbox.sync: keeps a local directory and a workspace directory in step
(ADR-20261218140941 slice 6).

Three-way against the base both sides last agreed on, kept in the same file
the gregale CLI uses, so the two can take turns. An edit to a large file
sends only the chunks around it (chunks.py); a sync holds up to
SYNC_MAX_TRANSFER_BYTES in memory. For trees over that and the git fast path,
use `gregale sandbox session sync`. Edits of one text file made on both sides
are merged when they are apart, and local files a sync replaces are kept for
undo_sync (synckeep.py). Both sides apply all or nothing: a conflict changes nothing and is
reported.
"""

from __future__ import annotations

import dataclasses
import json
import os
from dataclasses import dataclass, field
from typing import Dict, List, Optional

from . import wsync
from .chunks import ChunkCounts, pull_chunks, push_chunks
from .connection import Connection
from .errors import NotFoundException, SandboxException, SyncConflictException
from .synckeep import MERGE_MAX_BYTES, Bases, HashFile, Keeper, default_state_dir, is_text, mergeable, read_entry, sha256
from .textmerge import merge_text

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
    op: str  # "put", "delete" or "merge"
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
    #: Files both sides edited that were merged, here and in the sandbox.
    merged: List[str] = field(default_factory=list)
    #: The local files this sync replaced or deleted:
    #: ``undo_sync(local_dir, from_id=kept_as)`` brings them back.
    kept_as: Optional[str] = None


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


def _fetch(conn: Connection, rel: str, paths: List[str]) -> List[wsync.StreamOp]:
    res = conn.call(
        "POST",
        "/files:fetch",
        query={"path": rel, "chunked": "true"},
        body=("\n".join(paths) + "\n").encode(),
        content_type="text/plain",
        accept="application/gzip",
    )
    try:
        body = res.read()
    finally:
        res.close()
    return wsync.read_stream(body, SYNC_MAX_TRANSFER_BYTES)


@dataclass
class _Merged:
    """A file both sides edited, merged; theirs is the sandbox's version it took in."""

    entry: wsync.Entry
    data: bytes
    theirs: bytes


def _broke_json(p: str, merged: bytes, texts: List[bytes]) -> bool:
    """A merge that left a .json file no longer JSON although every version it came from was."""

    def valid(text: bytes) -> bool:
        try:
            json.loads(text)
            return True
        except ValueError:
            return False

    return p.lower().endswith(".json") and not valid(merged) and all(valid(t) for t in texts)


def _merge_conflicts(
    conn: Connection, rel: str, root: str, bases: Bases, conflicts: List[wsync.Conflict], base: wsync.Index, local: wsync.Index, remote: wsync.Index
) -> Dict[str, _Merged]:
    """Merges what it can of the conflicts, changing nothing on either side."""
    have = {}
    for c in conflicts:
        b, ours = base.get(c.path), local.get(c.path)
        if b is None or ours is None or not all(mergeable(e) for e in (b, ours, remote.get(c.path))):
            continue
        was = bases.get(b.hash)
        mine = read_entry(root, ours) if was is not None else None
        if was is not None and mine is not None and is_text(mine):
            have[c.path] = (was, mine)
    out: Dict[str, _Merged] = {}
    if not have:
        return out
    for op in _fetch(conn, rel, sorted(have)):
        # Not what the plan saw, or not text: it stays a conflict.
        if op.path not in have or op.chunks is not None or sha256(op.data) != remote[op.path].hash or not is_text(op.data):
            continue
        texts = [*have[op.path], op.data]
        merged = merge_text(*texts)
        if merged is None or len(merged) > MERGE_MAX_BYTES or _broke_json(op.path, merged, texts):
            continue
        # The executable bit is merged too: the side that changed it wins.
        b, ours, theirs = base[op.path], local[op.path], remote[op.path]
        mode = theirs.mode if bool(ours.mode & 0o111) == bool(b.mode & 0o111) else ours.mode
        out[op.path] = _Merged(wsync.Entry(path=op.path, type="file", mode=mode, size=len(merged), hash=sha256(merged)), merged, op.data)
    return out


def _push(conn: Connection, rel: str, local: str, ops: List[wsync.Op], remote: wsync.Index) -> SyncSide:
    counts = push_chunks(conn, rel, local, ops, lambda p: _is_file(remote, p), SYNC_MAX_TRANSFER_BYTES)
    if sum(op.entry.size for op in ops if op.entry is not None and op.chunks is None) > SYNC_MAX_TRANSFER_BYTES:
        raise ValueError(
            f"the changed files are over {SYNC_MAX_TRANSFER_BYTES} bytes; sync a smaller directory or use the gregale CLI, which streams them"
        )
    got = conn.json("POST", "/files:sync", query={"path": rel}, body=wsync.write_stream(local, ops), content_type="application/gzip")
    return SyncSide(int(got.get("written", 0)), int(got.get("deleted", 0)), int(got.get("bytes", 0)), counts if counts.chunks else None)


@dataclass
class SyncState:
    """What a watch (syncwatch.py) keeps between its syncs."""

    hashes: HashFile
    #: The local tree as the last sync left it: what it read, with what it
    #: wrote. An edit saved meanwhile is not in it.
    tree: wsync.Index = field(default_factory=dict)
    #: The last scan's, with the nested .gitignore patterns.
    matcher: wsync.Matcher = field(default_factory=lambda: wsync.Matcher([]))


def sync_workspace(
    conn: Connection,
    local_dir: str,
    *,
    to: Optional[str] = None,
    direction: str = "both",
    on_conflict: str = "fail",
    dry_run: bool = False,
    allow_deletes: bool = False,
    merge: bool = True,
    state_dir: Optional[str] = None,
    state: Optional[SyncState] = None,
) -> SyncResult:
    """Syncs local_dir with a directory of the session's workspace."""
    wsync.valid_policy(direction, on_conflict)
    rel = wsync.workspace_rel(to)
    local = os.path.abspath(local_dir)
    matcher = wsync.Matcher(wsync.root_ignore(local))
    state_dir = state_dir or default_state_dir()
    hashes = state.hashes if state else HashFile(state_dir, local)
    hashes.begin()
    scanned, _ = wsync.scan(local, matcher, max_entries=SYNC_MAX_ENTRIES, cache=hashes)
    hashes.save()
    remote_entries = _remote_manifest(conn, rel, matcher)
    state_file = wsync.base_path(state_dir, conn.sandbox_id, local, rel)
    agreed, git_head = wsync.load_base(state_file, conn.sandbox_id, local, rel)
    before = wsync.new_index(scanned)
    tree = dict(before)
    if state:
        state.tree, state.matcher = tree, matcher
    remote_idx = wsync.new_index(remote_entries)
    bases = Bases(state_file)
    merges = merge and direction == "both" and on_conflict in ("fail", "keep-both")
    merged: Dict[str, _Merged] = {}
    if merges:
        both = wsync.plan_sync(agreed, before, remote_idx, direction, "fail").conflicts
        merged = _merge_conflicts(conn, rel, local, bases, both, agreed, before, remote_idx)
    # Plan as if the merges were written here: the sandbox's version is then
    # the one last agreed on, and the merged file a local edit of it to push.
    base = {**agreed, **{p: remote_idx[p] for p in merged}}
    local_idx = {**before, **{p: m.entry for p, m in merged.items()}}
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
        + [SyncPlannedOp("pull", "merge", p) for p in merged]
        + [SyncPlannedOp("push", op.kind, op.path) for op in plan.push],
        kept_both=plan.keep_both,
        conflicts=plan.conflicts,
        left_local=plan.left_local,
        left_remote=plan.left_remote,
        held_deletes=[] if allow_deletes else wsync.bulk_deletes(plan, base),
        merged=list(merged),
    )
    if plan.conflicts or result.held_deletes or dry_run:
        return result

    keeper = Keeper(state_dir, local, conn.sandbox_id)

    def save_pulled(b: wsync.Index, here: wsync.Index) -> None:
        # A sync that stops after it changed the local tree keeps a base that
        # records it, so the next one does not see those paths as changed on
        # both sides.
        if result.pulled.written + result.pulled.deleted == 0:
            return
        entries = sorted(wsync.next_base(dataclasses.replace(plan, push=[]), b, here, remote_idx).values(), key=lambda e: e.path)
        wsync.save_base(state_file, conn.sandbox_id, local, rel, entries, git_head)

    if plan.pull or plan.keep_both:
        written = [op for op in plan.pull if op.kind == "put"]
        deletes = [op for op in plan.pull if op.kind == "delete"]
        want = {op.path: wsync.version(op.entry) for op in written}
        expect = {op.path: op.base for op in written}
        rename = {}
        for p in plan.keep_both:
            want[p] = wsync.version(remote_idx.get(p))
            rename[p] = wsync.conflict_copy(p)
            expect[wsync.conflict_copy(p)] = wsync.ABSENT
        fetch = sorted(want)
        ops: List[wsync.StreamOp] = []
        counts = ChunkCounts()
        if fetch:
            ops = _fetch(conn, rel, fetch)
            counts = pull_chunks(conn, rel, local, ops, lambda p: _is_file(local_idx, p))
        # Puts and deletes apply together, so a directory the sandbox replaced
        # with a file (or a file with a directory) converges.
        applied = wsync.apply_pull(local, ops, want, expect, rename, deletes, preserve=keeper.keep)
        if not applied.applied:
            result.conflicts = applied.conflicts
            return result
        result.pulled = SyncSide(applied.written, applied.deleted, applied.bytes, counts if counts.chunks else None)
        result.kept_as = keeper.id
        for op in plan.pull:
            if op.entry is not None:
                tree[op.path] = op.entry
            else:
                tree.pop(op.path, None)
        for p in plan.keep_both:
            tree[wsync.conflict_copy(p)] = remote_idx[p]

    if merged:
        puts = [wsync.StreamOp(kind="put", path=p, type="file", mode=m.entry.mode, size=len(m.data), hash=m.entry.hash, data=m.data) for p, m in merged.items()]
        try:
            applied = wsync.apply_pull(
                local,
                puts,
                {p: wsync.version(m.entry) for p, m in merged.items()},
                {p: wsync.version(before.get(p)) for p in merged},
                {},
                preserve=keeper.keep,
            )
        except (OSError, ValueError):
            save_pulled(agreed, before)
            raise
        if not applied.applied:
            save_pulled(agreed, before)
            result.merged, result.conflicts = [], applied.conflicts
            return result
        result.kept_as = keeper.id
        result.pulled.written += applied.written
        tree.update({p: m.entry for p, m in merged.items()})
        # Should the push fail, the next sync merges from these.
        for m in merged.values():
            try:
                bases.put(sha256(m.theirs), m.theirs)
            except OSError:
                pass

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
            save_pulled(base, local_idx)
            result.conflicts = err.conflicts
            return result

    result.applied = True
    nxt = sorted(wsync.next_base(plan, base, local_idx, remote_idx).values(), key=lambda e: e.path)
    wsync.save_base(state_file, conn.sandbox_id, local, rel, nxt, git_head)
    if merges:
        bases.keep(local, nxt)
    return result
