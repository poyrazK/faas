"""Empty directories in a sync (ADR-20261218140941 amendment 12), as
pkg/wsync's dirs.go plans and applies them.

A directory is no entry: it has no version to compare and none to conflict
over. Each side lists the directories that hold nothing synced, and plan_dirs
decides, once the files' plan is known, which to make and which to remove.
"""

from __future__ import annotations

import os
from dataclasses import dataclass, field
from typing import Dict, Iterable, List, Set, Tuple, Union

from . import wsync
from .wsync import Dirs, Index


@dataclass
class DirSide:
    """One side: its directories, its files, and its files once the files' plan is applied."""

    dirs: Dirs
    files: Index
    after: Index


@dataclass
class DirPlan:
    """What a sync does to directories, after its files."""

    push_make: List[str] = field(default_factory=list)
    push_remove: List[str] = field(default_factory=list)
    pull_make: List[str] = field(default_factory=list)
    pull_remove: List[str] = field(default_factory=list)
    #: The empty directories both sides have afterwards.
    base: List[str] = field(default_factory=list)

    def push_ops(self) -> List[Tuple[str, str]]:
        """The changes in the sandbox as (op, path), in the order they are made."""
        return [("rmdir", p) for p in self.push_remove] + [("mkdir", p) for p in self.push_make]

    def pull_ops(self) -> List[Tuple[str, str]]:
        return [("rmdir", p) for p in self.pull_remove] + [("mkdir", p) for p in self.pull_make]


def syncable_remote_dir(p: object, matcher: Union[wsync.Matcher, wsync.WalkMatcher]) -> bool:
    """Whether a directory the sandbox lists may be planned on, as syncable_remote_entry."""
    return isinstance(p, str) and wsync.valid_path(p) and not matcher.ignored(p, True)


def files_after(plan: wsync.SyncPlan, local: Index, remote: Index) -> Tuple[Index, Index]:
    """Each side's files once the plan is applied."""

    def apply(idx: Index, ops: List[wsync.Op]) -> Index:
        out = dict(idx)
        for op in ops:
            if op.entry is not None:
                out[op.path] = op.entry
            else:
                out.pop(op.path, None)
        return out

    here = apply(local, plan.pull)
    here.update({wsync.conflict_copy(p): remote[p] for p in plan.keep_both})
    return here, apply(remote, plan.push)


def _parent(p: str) -> str:
    return p.rpartition("/")[0]


def _above(files: Iterable[str], dirs: Iterable[str] = ()) -> Set[str]:
    """Every directory a side has: its files' parents, and dirs with theirs."""
    out: Set[str] = set()
    for p in [*(_parent(f) for f in files), *dirs]:
        while p and p not in out:
            out.add(p)
            p = _parent(p)
    return out


def _beneath_file(files: Index, d: str) -> bool:
    """Whether a file or link is at d or above it."""
    while d:
        if d in files:
            return True
        d = _parent(d)
    return False


def plan_dirs(base: List[str], base_files: Index, local: DirSide, remote: DirSide, direction: str) -> DirPlan:
    """pkg/wsync's PlanDirs: a directory made on one side is made on the
    other, one gone from one side is removed from the other, and one that a
    delete of its last file would remove stays where the other side still has
    it."""
    can_push, can_pull = direction != "pull", direction != "push"
    in_base = _above(base_files, base)
    on_local, on_remote = _above(local.files, local.dirs), _above(remote.files, remote.dirs)
    files_local, files_remote = _above(local.after), _above(remote.after)
    every = sorted({*base, *local.dirs, *remote.dirs})
    plan = DirPlan()
    keep_local, keep_remote = dict(local.dirs), dict(remote.dirs)
    for d in every:
        if d not in in_base or (d in on_local) == (d in on_remote):
            continue
        # One that holds what the sync skips stays.
        if can_pull and d in local.dirs and d not in files_local:
            if not local.dirs[d]:
                plan.pull_remove.append(d)
            del keep_local[d]
        elif can_push and d in remote.dirs and d not in files_remote:
            if not remote.dirs[d]:
                plan.push_remove.append(d)
            del keep_remote[d]
    # What each side has once its files are synced and its removes are made.
    has_local, has_remote = _above(local.after, keep_local), _above(remote.after, keep_remote)
    for d in every:
        if can_push and keep_local.get(d) is False and d not in has_remote and not _beneath_file(remote.after, d):
            plan.push_make.append(d)
            has_remote.add(d)
        if can_pull and keep_remote.get(d) is False and d not in has_local and not _beneath_file(local.after, d):
            plan.pull_make.append(d)
            has_local.add(d)
        if (d in has_local and d in has_remote) or (d in base and (d in has_local or d in has_remote)):
            plan.base.append(d)
    return plan


def apply_dirs(root: str, remove: List[str], make: List[str]) -> None:
    """Removes, then makes, directories under root, passing through no link.
    One to remove that is not empty stays, and one to make whose place is
    taken is skipped: a later sync compares what is there then."""

    def inside(d: str) -> bool:
        if not wsync.valid_path(d):
            raise ValueError(f"{d!r} is not a directory inside the synced directory")
        try:
            wsync.refuse_linked_parents(root, d)
        except (OSError, ValueError):
            return False
        return True

    for d in reversed(remove):
        if not inside(d):
            continue
        if os.path.islink(os.path.join(root, *d.split("/"))):
            continue  # Windows' rmdir would remove the link
        try:
            # The directories it leaves empty go too, as after a deleted file.
            while d:
                os.rmdir(os.path.join(root, *d.split("/")))
                d = _parent(d)
        except OSError:
            pass  # not empty, or gone
    for d in make:
        if not inside(d):
            continue
        try:
            os.makedirs(os.path.join(root, *d.split("/")), exist_ok=True)
        except (FileExistsError, NotADirectoryError):
            pass
        except FileNotFoundError:
            # Windows' answer for a directory beneath a file.
            if os.name != "nt":
                raise


def tree_of(files: Index, dirs: Dirs) -> Dict[str, str]:
    """A scan as a watch compares it: its files, and each empty directory as ``path/``."""
    return {**{p: wsync.version(e) for p, e in files.items()}, **{f"{d}/": "dir" for d, skips in dirs.items() if not skips}}
