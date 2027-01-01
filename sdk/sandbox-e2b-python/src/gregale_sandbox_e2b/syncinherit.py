"""The record a session never synced with a directory starts from: that of the
session it was started from (ADR-20261218140941 amendment 13), as pkg/wsync's
inherit.go. A fork holds its source's files, so an edit made in it is an edit
of what the source's last sync agreed on, not a conflict."""

from __future__ import annotations

import urllib.parse
from typing import Optional, Tuple

from . import wsync
from .api import ApiError
from .connection import Connection, parse_time
from .errors import SandboxException

#: How far up a tree of forks a sync looks.
_MAX_DEPTH = 16


def _source_of(conn: Connection, sandbox_id: str) -> Optional[Tuple[str, float]]:
    """The session one was started from, and when its workspace was taken, on
    this computer's clock in Unix milliseconds."""
    view, offset = conn.api.control_at("GET", f"/v1/sandboxes/{urllib.parse.quote(sandbox_id, safe='')}")
    if view.get("forked_from"):
        return view["forked_from"], (parse_time(view["created_at"]).timestamp() - offset) * 1000
    if not view.get("checkpoint_id"):
        return None
    cp = conn.api.control("GET", f"/v1/sandbox-checkpoints/{urllib.parse.quote(view['checkpoint_id'], safe='')}")
    return cp["source_sandbox_id"], (parse_time(cp["created_at"]).timestamp() - offset) * 1000


def inherit_base(
    conn: Connection, state_dir: str, local: str, rel: str, remote: wsync.Index, remote_dirs: Optional[wsync.Dirs]
) -> Optional[Tuple[wsync.Agreed, str]]:
    """The nearest record above the session, cut to what the session may take
    from it, and the session it belongs to."""
    sandbox_id = conn.sandbox_id
    for _ in range(_MAX_DEPTH):
        try:
            source = _source_of(conn, sandbox_id)
        except (ApiError, SandboxException, OSError, ValueError, KeyError):
            return None  # a session or checkpoint already gone
        if source is None or not source[0]:
            return None
        sandbox_id, taken = source
        agreed = wsync.load_base(wsync.base_path(state_dir, sandbox_id, local, rel), sandbox_id, local, rel)
        if agreed is None:
            continue
        # Saved before the workspace was taken: the session holds all it says,
        # or edits of it.
        if agreed.synced_at and agreed.synced_at <= taken:
            return agreed, sandbox_id
        # Saved later, it may name versions the session never had, and a plan
        # on it would bring the older ones back here: take only what matches.
        base = {p: e for p, e in agreed.base.items() if p in remote and wsync.version(remote[p]) == wsync.version(e)}
        return wsync.Agreed(base, [d for d in agreed.dirs if d in (remote_dirs or {})], sending=agreed.sending), sandbox_id
    return None
