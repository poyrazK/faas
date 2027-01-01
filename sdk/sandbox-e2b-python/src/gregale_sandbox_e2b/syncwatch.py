"""Sandbox.sync_watch: sync once, then again whenever either side changes
(ADR-20261218140941 slice 4).

Local changes are found by rescanning, which reads only files whose size,
times or inode changed; the sandbox's come from a passive files:watch, which
is not session activity: the session still freezes and pauses on its idle
timers, and the watch opens again once it runs. Each time it opens the
directory is synced once, for what changed while nothing was listening.
"""

from __future__ import annotations

import os
import posixpath
import threading
import time
from typing import Any, Callable, Optional

from . import wsync
from .connection import LIVE, PLACED, Connection
from .errors import NotFoundException, UnsupportedException
from .filesystem import _response_socket, _sse_events, _wake_reader
from .sync import SYNC_MAX_ENTRIES, SyncResult, SyncState, sync_workspace
from .syncdirs import tree_of
from .synckeep import HashFile, default_state_dir

#: How long a burst of changes gets to settle.
_SETTLE_S = 0.3
#: How long a failed sync, or a sandbox watch that ended or was refused, waits.
_RETRY_S = 15.0


class SyncWatch:
    """A running sync_watch; stop() ends it, as leaving a with block does."""

    def __init__(self, conn: Connection, local: str, rel: str, state: SyncState, poll: float, on_sync: Any, on_error: Any, options: Any) -> None:
        self._conn, self._local, self._rel, self._state = conn, local, rel, state
        self._poll, self._on_sync, self._on_error, self._options = poll, on_sync, on_error, options
        self._stopped = False
        self._remote_due = False
        self._in_callback = False
        self._loop_wake, self._remote_wake = threading.Event(), threading.Event()
        self._lock = threading.Lock()
        self._res: Any = None
        #: Why watching ended by itself: the session has ended, or a callback raised.
        self.error: Optional[Exception] = None
        #: The first sync's result.
        self.first: SyncResult = self._sync()
        self._report(self.first)
        self._threads = [threading.Thread(target=t, name="gregale-sync-watch", daemon=True) for t in (self._run, self._watch_remote)]
        for t in self._threads:
            t.start()

    def __enter__(self) -> "SyncWatch":
        return self

    def __exit__(self, *exc: Any) -> None:
        self.stop()

    @property
    def running(self) -> bool:
        return self._threads[0].is_alive()

    def stop(self) -> None:
        """Ends watching, once a sync under way has finished."""
        self._end()
        # The threads wait for a callback, so one that calls stop must not wait for them.
        if not self._in_callback:
            for t in self._threads:
                t.join()

    def _end(self) -> None:
        with self._lock:
            self._stopped = True
            res = self._res
        self._loop_wake.set()
        self._remote_wake.set()
        if res is not None:
            _cut(res)

    def _sync(self) -> SyncResult:
        return sync_workspace(self._conn, self._local, state=self._state, **self._options)

    def _call(self, handler: Optional[Callable[[Any], Any]], value: Any) -> None:
        if handler is None:
            return
        self._in_callback = True
        try:
            handler(value)
        finally:
            self._in_callback = False

    def _report(self, r: SyncResult) -> None:
        if r.planned or r.conflicts or r.held_deletes:
            self._call(self._on_sync, r)

    def _local_changed(self) -> bool:
        """Whether the local tree differs from what the last sync left."""
        try:
            matcher = wsync.local_matcher(self._local)
            self._state.hashes.begin()
            dirs: wsync.Dirs = {}
            entries, _ = wsync.scan(self._local, matcher, max_entries=SYNC_MAX_ENTRIES, cache=self._state.hashes, dirs=dirs)
        except (OSError, ValueError):
            return True  # let the sync report it
        for e in entries:
            wsync.recall_exec(e, self._state.tree.get(e.path, "").endswith(":x"))
        return tree_of(wsync.new_index(entries), dirs) != self._state.tree

    def _run(self) -> None:
        try:
            self._follow()
        except Exception as err:
            self.error = err
        finally:
            self._end()

    def _follow(self) -> None:
        retry_at, scan_s = 0.0, 0.0
        while not self._stopped:
            if retry_at:
                time_left = retry_at - time.monotonic()
                if time_left > 0:
                    self._loop_wake.wait(time_left)
                    self._loop_wake.clear()
                    continue
            elif not self._remote_due:
                self._loop_wake.wait(max(self._poll, 5 * scan_s))
            self._loop_wake.clear()
            if self._stopped:
                return
            if not retry_at and not self._remote_due:
                started = time.monotonic()
                changed = self._local_changed()
                scan_s = time.monotonic() - started
                if not changed:
                    continue
            self._loop_wake.wait(_SETTLE_S)
            if self._stopped:
                return
            # Only a local change reopens the sandbox watch early: were a sync
            # the watch's own opening asked for to do it, one that keeps
            # ending would spin.
            reopen = not retry_at and not self._remote_due
            retry_at, self._remote_due = 0.0, False
            try:
                result = self._sync()
            except Exception as err:
                if self._stopped:
                    return
                self._call(self._on_error, err)
                if self._session_ended():
                    raise
                retry_at = time.monotonic() + _RETRY_S
                continue
            if reopen:
                self._remote_wake.set()  # the sync may have resumed the session
            self._report(result)

    def _session_ended(self) -> bool:
        try:
            view = self._conn.read()
            return view.get("state") not in LIVE or bool(view.get("close_requested_at"))
        except NotFoundException:
            return True
        except Exception:
            return False

    def _watch_remote(self) -> None:
        """Keeps a passive watch on the sandbox directory open while the session runs."""
        conn = Connection(self._conn.api, self._conn.sandbox_id, ready_timeout=self._conn.ready_timeout)
        while not self._stopped:
            try:
                if conn.read().get("state") in PLACED:
                    self._listen(conn)
            except UnsupportedException:
                # A node or image that has no passive watch: the sandbox's
                # changes come with each local one's sync.
                return
            except Exception:
                pass  # refused or cut: opened again below
            if not self._stopped:
                self._remote_wake.wait(_RETRY_S)
                self._remote_wake.clear()

    def _listen(self, conn: Connection) -> None:
        query = {"path": self._rel, "recursive": "true", "passive": "true", "timeout_ms": 0}
        # The socket timeout bounds one read; an idle watch gets a keepalive every 15 s.
        res = conn.call("GET", "/files:watch", query=query, accept="text/event-stream", timeout=60)
        with self._lock:
            self._res = res
        try:
            if self._stopped:
                return
            for event, value in _sse_events(res):
                if event in ("end", "error"):
                    return
                value = value or {}
                name = posixpath.normpath(value.get("name") or ".")
                # ready: nothing heard the sandbox before; dropped: any path may have changed.
                if event != "change" or name == "." or not self._state.matcher.ignored(name, bool(value.get("is_dir"))):
                    self._remote_due = True
                    self._loop_wake.set()
        finally:
            with self._lock:
                self._res = None
            res.close()


def _cut(res: Any) -> None:
    """Wakes a thread blocked reading res; that thread then closes it."""
    sock = _response_socket(res)
    if sock is None:
        res.close()
        return
    _wake_reader(sock)


def watch_workspace(conn: Connection, local_dir: str, *, poll: float = 2.0, on_sync: Any = None, on_error: Any = None, **options: Any) -> SyncWatch:
    """Syncs local_dir with the workspace and keeps the two in step."""
    if "dry_run" in options or "state" in options:
        raise TypeError("sync_watch takes sync's options, but for dry_run")
    local = os.path.abspath(local_dir)
    rel = wsync.workspace_rel(options.get("to"))
    state = SyncState(HashFile(options.get("state_dir") or default_state_dir(), local))
    # Its own connection: the caller's may be used meanwhile.
    own = Connection(conn.api, conn.sandbox_id, conn.envs, conn.ready_timeout)
    return SyncWatch(own, local, rel, state, poll, on_sync, on_error, options)
