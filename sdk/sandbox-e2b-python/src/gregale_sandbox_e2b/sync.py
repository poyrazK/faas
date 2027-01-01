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
from typing import Any, Dict, List, Optional, Sequence, Tuple, Union

from . import wsync
from .chunks import ChunkCounts, pull_chunks, push_chunks
from .connection import Connection
from .errors import InvalidArgumentException, NotFoundException, SandboxException, SyncConflictException
from .syncdirs import DirPlan, DirSide, apply_dirs, files_after, plan_dirs, syncable_remote_dir, tree_of
from .syncinherit import inherit_base
from .synckeep import MERGE_MAX_BYTES, Bases, HashFile, Keeper, default_state_dir, is_text, kept_exec, mergeable, read_entry, sha256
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
    op: str  # "put", "delete", "merge", or "mkdir" and "rmdir" for an empty directory
    path: str
    #: For a pulled file, the sandbox's version, which only takes ("-" for a
    #: deleted one).
    version: Optional[str] = None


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
    #: Paths only did not pick that differ.
    left_out: List[str] = field(default_factory=list)
    #: Local paths no rule skips that a sync cannot carry: ones this user may
    #: not read, or with a line break in the name. They stay as they are on
    #: both sides.
    skipped: List[wsync.Skipped] = field(default_factory=list)
    #: Deletes over the limit: without ``allow_deletes`` they stop the sync
    #: before it changes anything.
    held_deletes: List[wsync.BulkDelete] = field(default_factory=list)
    #: Files both sides edited that were merged, here and in the sandbox.
    merged: List[str] = field(default_factory=list)
    #: The local files this sync replaced or deleted:
    #: ``undo_sync(local_dir, from_id=kept_as)`` brings them back.
    kept_as: Optional[str] = None
    #: The session whose record this first sync of a fork compared with.
    inherited_from: Optional[str] = None


def _remote_manifest(conn: Connection, rel: str, matcher: wsync.Matcher, want_dirs: bool) -> Tuple[List[wsync.Entry], Optional[wsync.Dirs]]:
    """The sandbox directory's files, and its directories that hold nothing
    synced: None when the session cannot sync those. For a directory that does
    not exist yet, whether it can is asked only when want_dirs."""
    ask = {"path": rel, "ignore": matcher.patterns}
    try:
        try:
            return _read_manifest(conn, {**ask, "dirs": True}, matcher)
        except InvalidArgumentException as err:
            # A gateway from before directory lists refuses the field.
            if "validation_failed" not in str(err):
                raise
            return _read_manifest(conn, ask, matcher)
    except NotFoundException as err:
        if "sandbox_entry_not_found" not in str(err):
            raise
    if want_dirs:
        try:
            if _read_manifest(conn, {"path": ".", "ignore": ["*"], "dirs": True}, matcher)[1] is not None:
                return [], {}
        except (SandboxException, OSError, ValueError):
            pass
    return [], None


def _read_manifest(conn: Connection, ask: Dict[str, Any], matcher: wsync.Matcher) -> Tuple[List[wsync.Entry], Optional[wsync.Dirs]]:
    res = conn.call("POST", "/files:manifest", json_body=ask, accept="application/x-ndjson")
    try:
        text = res.read().decode()
    finally:
        res.close()
    entries: List[wsync.Entry] = []
    dirs: wsync.Dirs = {}
    kept = wsync.WalkMatcher(matcher)
    end: Optional[Dict[str, Any]] = None
    for line in text.split("\n"):
        if not line.strip():
            continue
        d = json.loads(line)
        if "end" in d:
            end = d["end"]
        elif d.get("type") == "dir":
            if syncable_remote_dir(d.get("path"), kept):
                dirs[d["path"]] = d.get("size", 0) > 0
        else:
            e = wsync.Entry.from_json(d)
            if wsync.syncable_remote_entry(e, kept):
                entries.append(e)
    if end is None:
        raise ValueError("the sandbox manifest was cut short; sync again")
    return entries, dirs if end.get("dirs") else None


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


def _push(conn: Connection, rel: str, local: str, ops: List[wsync.Op], dirs: Sequence[Tuple[str, str]], remote: wsync.Index) -> SyncSide:
    counts = push_chunks(conn, rel, local, ops, lambda p: _is_file(remote, p), SYNC_MAX_TRANSFER_BYTES)
    if sum(op.entry.size for op in ops if op.entry is not None and op.chunks is None) > SYNC_MAX_TRANSFER_BYTES:
        raise ValueError(
            f"the changed files are over {SYNC_MAX_TRANSFER_BYTES} bytes; sync a smaller directory or use the gregale CLI, which streams them"
        )
    got = conn.json("POST", "/files:sync", query={"path": rel}, body=wsync.write_stream(local, ops, dirs), content_type="application/gzip")
    return SyncSide(int(got.get("written", 0)), int(got.get("deleted", 0)), int(got.get("bytes", 0)), counts if counts.chunks else None)


@dataclass
class SyncState:
    """What a watch (syncwatch.py) keeps between its syncs."""

    hashes: HashFile
    #: The local tree (tree_of) as the last sync left it: what it read, with
    #: what it wrote. An edit saved meanwhile is not in it.
    tree: Dict[str, str] = field(default_factory=dict)
    #: The last scan's, with the nested .gitignore patterns.
    matcher: wsync.Matcher = field(default_factory=lambda: wsync.Matcher([]))


def _selected(o: Union[str, wsync.Selected]) -> wsync.Selected:
    """A path of only, checked."""
    s = wsync.Selected(o) if isinstance(o, str) else o
    p = (s.path[2:] if s.path.startswith("./") else s.path).rstrip("/")
    if p != "." and not wsync.valid_path(p):
        raise ValueError(f"{s.path!r} is not a path in the synced directory")
    return wsync.Selected(p, s.version)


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
    only: Optional[Sequence[Union[str, wsync.Selected]]] = None,
    state: Optional[SyncState] = None,
) -> SyncResult:
    """Syncs local_dir with a directory of the session's workspace."""
    wsync.valid_policy(direction, on_conflict)
    rel = wsync.workspace_rel(to)
    picked = None if only is None else [_selected(o) for o in only]
    local = os.path.abspath(local_dir)
    matcher = wsync.local_matcher(local)
    state_dir = state_dir or default_state_dir()
    hashes = state.hashes if state else HashFile(state_dir, local)
    hashes.begin()
    local_dirs: wsync.Dirs = {}
    skipped: List[wsync.Skipped] = []
    scanned, _ = wsync.scan(local, matcher, max_entries=SYNC_MAX_ENTRIES, cache=hashes, dirs=local_dirs, skipped=skipped)
    hashes.save()
    remote_entries, remote_dirs = _remote_manifest(conn, rel, matcher, bool(local_dirs))
    state_file = wsync.base_path(state_dir, conn.sandbox_id, local, rel)
    all_local = wsync.new_index(scanned)
    all_remote = wsync.new_index(remote_entries)
    record, inherited = wsync.load_base(state_file, conn.sandbox_id, local, rel), None
    if record is None and all_remote:
        found = inherit_base(conn, state_dir, local, rel, all_remote, remote_dirs)
        if found:
            record, inherited = found
    record = record or wsync.Agreed()
    agreed, git_head, sending = record.base, record.git_head, record.sending
    agreed_dirs = sending.landed(agreed, record.dirs, all_remote, remote_dirs)
    bases_from = wsync.record_name(wsync.base_path(state_dir, inherited, local, rel)) if inherited else record.bases_from
    wsync.recall_exec_from(all_local, agreed, all_remote, kept_exec(state_dir, local))
    tree = tree_of(all_local, local_dirs)
    if state:
        state.tree, state.matcher = tree, matcher
    bases = Bases(state_file, Bases(os.path.join(state_dir, bases_from + ".json")) if bases_from else None)
    unreadable = wsync.Unreadable(skipped)
    held_files = unreadable.hold(agreed, all_local, all_remote)
    for o in picked or []:
        if o.version is not None and unreadable.has(o.path):
            raise SandboxException(f"{o.path} cannot be read here, so its reviewed version cannot be synced")
    changed = [o.path for o in picked or [] if o.version is not None and wsync.version(all_remote.get(o.path)) != o.version]
    if changed:
        raise SandboxException(f"the sandbox changed {', '.join(changed)} since the reviewed version; nothing was changed here")
    before, remote_idx, left_out = wsync.narrow(picked, agreed, all_local, all_remote)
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
    held_links = wsync.hold_links(plan, base, local_idx, remote_idx)
    if held_links:
        plan = wsync.plan_sync(base, local_idx, remote_idx, direction, on_conflict)
        skipped = sorted(skipped + [wsync.Skipped(p, wsync.SKIPPED_LINK) for p in held_links], key=lambda s: s.path)
        held_files += sum(p in base for p in held_links)
    dirs = DirPlan(base=agreed_dirs)
    if remote_dirs is not None and picked is None:
        local_after, remote_after = files_after(plan, local_idx, remote_idx)
        dirs = plan_dirs(agreed_dirs, base, DirSide(local_dirs, local_idx, local_after), DirSide(remote_dirs, remote_idx, remote_after), direction)
        dirs.base = sorted({*dirs.base, *(d for d in agreed_dirs if unreadable.has(d))})
    result = SyncResult(
        sandbox_id=conn.sandbox_id,
        local=local,
        remote="/workspace" if rel == "." else f"/workspace/{rel}",
        direction=direction,
        dry_run=dry_run,
        in_sync=plan.in_sync - sum(p in agreed for p in left_out) - held_files,
        planned=[SyncPlannedOp("pull", op.kind, op.path, wsync.version(remote_idx.get(op.path))) for op in plan.pull]
        + [SyncPlannedOp("pull", "put", wsync.conflict_copy(p), wsync.version(remote_idx.get(p))) for p in plan.keep_both]
        + [SyncPlannedOp("pull", "merge", p, wsync.version(remote_idx.get(p))) for p in merged]
        + [SyncPlannedOp("push", op.kind, op.path) for op in plan.push]
        + [SyncPlannedOp("pull", *op) for op in dirs.pull_ops()]
        + [SyncPlannedOp("push", *op) for op in dirs.push_ops()],
        kept_both=plan.keep_both,
        conflicts=plan.conflicts,
        left_local=plan.left_local,
        left_remote=plan.left_remote,
        left_out=left_out,
        skipped=skipped,
        held_deletes=[] if allow_deletes else wsync.bulk_deletes(plan, base),
        merged=list(merged),
        inherited_from=inherited,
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
        wsync.save_base(state_file, conn.sandbox_id, local, rel, entries, agreed_dirs, git_head, sending, bases_from)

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
        applied = wsync.apply_pull(local, ops, want, expect, rename, deletes, preserve=keeper.keep, make_dirs=dirs.pull_make)
        if not applied.applied:
            result.conflicts = applied.conflicts
            return result
        result.pulled = SyncSide(applied.written, applied.deleted, applied.bytes, counts if counts.chunks else None)
        result.kept_as = keeper.id
        for op in plan.pull:
            if op.entry is not None:
                tree[op.path] = wsync.version(op.entry)
            else:
                tree.pop(op.path, None)
        for p in plan.keep_both:
            tree[wsync.conflict_copy(p)] = wsync.version(remote_idx[p])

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
        tree.update({p: wsync.version(m.entry) for p, m in merged.items()})
        # Should the push fail, the next sync merges from these.
        for m in merged.values():
            try:
                bases.put(sha256(m.theirs), m.theirs)
            except OSError:
                pass

    try:
        apply_dirs(local, dirs.pull_remove, dirs.pull_make)
    except (OSError, ValueError):
        save_pulled(base, local_idx)
        raise
    for d in dirs.pull_remove:
        tree.pop(f"{d}/", None)
    tree.update({f"{d}/": "dir" for d in dirs.pull_make})

    push_dirs = dirs.push_ops()
    if plan.push or push_dirs:
        # Saved before the push, so that one whose answer is lost is known for
        # this sync's own.
        sending = sending.plus(plan, [p for _, p in push_dirs])
        sent = sorted(wsync.next_base(dataclasses.replace(plan, push=[]), base, local_idx, remote_idx).values(), key=lambda e: e.path)
        wsync.save_base(state_file, conn.sandbox_id, local, rel, sent, agreed_dirs, git_head, sending, bases_from)
        try:
            try:
                result.pushed = _push(conn, rel, local, plan.push, push_dirs, remote_idx)
            except SandboxException as err:
                # The sandbox dropped a chunk it had (an edit there, a full
                # store): send again once.
                if "sandbox_sync_missing_chunks" not in str(err):
                    raise
                result.pushed = _push(conn, rel, local, plan.push, push_dirs, remote_idx)
        except SyncConflictException as err:
            save_pulled(base, local_idx)
            result.conflicts = err.conflicts
            return result

    result.applied = True
    nxt = sorted(wsync.next_base(plan, base, local_idx, remote_idx).values(), key=lambda e: e.path)
    wsync.save_base(state_file, conn.sandbox_id, local, rel, nxt, dirs.base, git_head, bases_from=None if merges else bases_from)
    if merges:
        bases.keep(local, nxt)
    return result
