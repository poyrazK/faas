"""Sandbox.transfer_to: bring one session's file changes into another, such as
a fork's work back into its source (ADR-20261218140941 amendment 20). The data
plane plans and applies it, so nothing passes through this process.
"""

from __future__ import annotations

from dataclasses import dataclass, field
from typing import Any, Dict, List, Optional, Sequence, Union

from . import wsync
from .connection import Connection

#: Longer than the data plane takes for one transfer.
_TIMEOUT_S = 90.0


@dataclass
class TransferChange:
    op: str  # "put", "delete", "merge", or "mkdir" and "rmdir" for an empty directory
    path: str
    #: This sandbox's version, which only takes ("-" for a deleted file).
    version: Optional[str] = None


@dataclass
class TransferConflict:
    """The versions of a path in both sandboxes, and the one they last had in common."""

    path: str
    from_version: str
    to_version: str
    base: str


@dataclass
class TransferResult:
    from_id: str
    to_id: str
    #: False on a dry run, and when conflicts or held deletes stopped it:
    #: nothing changed.
    applied: bool = False
    #: The two have no starting point on record, so every file that differs is
    #: a conflict.
    first: bool = False
    changes: List[TransferChange] = field(default_factory=list)
    written: int = 0
    deleted: int = 0
    bytes: int = 0
    conflicts: List[TransferConflict] = field(default_factory=list)
    #: Text files edited in both, whose edits were joined.
    merged: List[str] = field(default_factory=list)
    #: Paths changed only in the target, which it keeps.
    kept: List[str] = field(default_factory=list)
    #: Changed paths that only did not pick.
    left_out: List[str] = field(default_factory=list)
    held_deletes: Optional[wsync.BulkDelete] = None
    #: The whole length of each list over 1,000 paths, which are cut.
    totals: Dict[str, int] = field(default_factory=dict)
    #: Why the record of this transfer could not be kept.
    note: Optional[str] = None


def transfer(
    source: Connection,
    target: Connection,
    *,
    dir: Optional[str] = None,
    to_dir: Optional[str] = None,
    on_conflict: str = "fail",
    only: Optional[Sequence[Union[str, wsync.Selected]]] = None,
    allow_deletes: bool = False,
    merge: bool = True,
    dry_run: bool = False,
) -> TransferResult:
    path = wsync.workspace_rel(dir)
    body: Dict[str, Any] = {
        "from": {"sandbox_id": source.sandbox_id, "token": source.token(), "path": path},
        "path": path if to_dir is None else wsync.workspace_rel(to_dir),
        "on_conflict": on_conflict,
        "allow_deletes": allow_deletes,
        "no_merge": not merge,
        "dry_run": dry_run,
    }
    if only is not None:
        body["only"] = [{"path": o} if isinstance(o, str) else {"path": o.path, "version": o.version or ""} for o in only]
    res = target.json("POST", "/files:transfer", json_body=body, timeout=_TIMEOUT_S)
    held = res.get("held_deletes")
    return TransferResult(
        from_id=res["from"],
        to_id=res["to"],
        applied=bool(res.get("applied")),
        first=bool(res.get("first")),
        changes=[TransferChange(c["op"], c["path"], c.get("version")) for c in res.get("changes") or []],
        written=res.get("written", 0),
        deleted=res.get("deleted", 0),
        bytes=res.get("bytes", 0),
        conflicts=[TransferConflict(c["path"], c["from"], c["to"], c["base"]) for c in res.get("conflicts") or []],
        merged=res.get("merged") or [],
        kept=res.get("kept") or [],
        left_out=res.get("left_out") or [],
        held_deletes=wsync.BulkDelete(**{k: held[k] for k in ("side", "lost", "of", "paths")}) if held else None,
        totals=res.get("totals") or {},
        note=res.get("note"),
    )
