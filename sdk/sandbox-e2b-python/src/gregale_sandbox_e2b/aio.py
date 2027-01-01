"""AsyncSandbox: the E2B async API over the same client (ADR-20261027090013 §12).

Every call runs the synchronous client in a worker thread of this module's
own pool, so an event loop is never blocked and both APIs share one tested
HTTP path. Output handlers (on_stdout, on_stderr, on_pty, on_result,
on_error, ...) may be plain functions or coroutine functions; either way
they run on the caller's event loop, in order, and a command waits for each
before it reads more output.

Cancelling a call stops waiting for it. A cancelled create, create_many or
fork closes the sessions it started once they come up; a cancelled wait() or
iteration stops following the command, which keeps running, as
disconnect() does. A foreground commands.run() that is cancelled keeps
running in the sandbox until it ends or its timeout.
"""

from __future__ import annotations

import asyncio
import concurrent.futures
import functools
import inspect
import threading
from typing import Any, AsyncIterator, Callable, Dict, List, Optional, Union

from .commands import CommandHandle, Commands, Pty
from .filesystem import WatchHandle
from .sandbox import CheckpointInfo, Sandbox, SandboxPaginator, SnapshotPaginator, _kill_quietly
from .syncwatch import SyncWatch
from .template import Template
from .volume import Volume

# Commands followed with wait() hold a thread each until they end, so the
# pool is wider than asyncio's default executor.
MAX_THREADS = 128
_pool = concurrent.futures.ThreadPoolExecutor(max_workers=MAX_THREADS, thread_name_prefix="gregale-e2b")


def _on_loop(handler: Callable[..., Any], loop: asyncio.AbstractEventLoop) -> Callable[..., Any]:
    """A handler the worker thread calls that runs handler on loop and waits for it."""

    async def run(*args: Any) -> Any:
        out = handler(*args)
        return await out if inspect.isawaitable(out) else out

    return lambda *args: asyncio.run_coroutine_threadsafe(run(*args), loop).result()


def _handlers(kwargs: Dict[str, Any], loop: asyncio.AbstractEventLoop) -> Dict[str, Any]:
    return {k: _on_loop(v, loop) if k.startswith("on_") and callable(v) else v for k, v in kwargs.items()}


async def _call(fn: Callable[..., Any], *args: Any, on_cancel: Optional[Callable[[Any], None]] = None, **kwargs: Any) -> Any:
    """Runs fn in the pool. A call cannot be stopped midway: if the caller is
    cancelled, on_cancel gets fn's result once fn returns, from the worker
    thread, so it runs even when the event loop has closed by then."""
    loop = asyncio.get_running_loop()
    call = functools.partial(fn, *args, **_handlers(kwargs, loop))
    lock = threading.Lock()
    state: Dict[str, Any] = {"cancelled": False, "done": False, "result": None}

    def run() -> Any:
        result = call()
        with lock:
            state["done"], state["result"] = True, result
            cancelled = state["cancelled"]
        if cancelled and on_cancel is not None:
            on_cancel(result)
        return result

    fut = loop.run_in_executor(_pool, run)
    try:
        return await asyncio.shield(fut)
    except asyncio.CancelledError:
        with lock:
            state["cancelled"] = True
            done, result = state["done"], state["result"]
        # Nobody waits for the call any more, so asyncio must not report its error.
        fut.add_done_callback(lambda f: f.cancelled() or f.exception())
        if done and on_cancel is not None:
            _pool.submit(on_cancel, result)
        raise


def _close_started(result: Any) -> None:
    """Closes the sessions a cancelled create, create_many or fork started."""
    _kill_quietly(result if isinstance(result, list) else [result])


def _wrap(value: Any) -> Any:
    """The async twin of what a synchronous call answered."""
    if isinstance(value, Sandbox):
        return AsyncSandbox._of(value)
    if isinstance(value, list) and value and all(isinstance(v, Sandbox) for v in value):
        return [AsyncSandbox._of(v) for v in value]
    if isinstance(value, CommandHandle):
        return AsyncCommandHandle(value)
    if isinstance(value, WatchHandle):
        return AsyncWatchHandle(value)
    if isinstance(value, SyncWatch):
        return AsyncSyncWatch(value)
    if isinstance(value, SandboxPaginator):
        return AsyncSandboxPaginator(value)
    if isinstance(value, SnapshotPaginator):
        return AsyncSnapshotPaginator(value)
    if hasattr(value, "__next__") and not isinstance(value, (str, bytes)):
        return _AsyncIter(value)
    return value


class _AsyncIter:
    """An async iterator over a synchronous one (a file stream), a step per thread hop."""

    _END = object()

    def __init__(self, it: Any) -> None:
        self._it = it

    def __aiter__(self) -> "_AsyncIter":
        return self

    async def __anext__(self) -> Any:
        item = await _call(next, self._it, self._END)
        if item is self._END:
            raise StopAsyncIteration
        return item


class _AsyncProxy:
    """Public methods of a synchronous object, as coroutines; attributes as they are."""

    def __init__(self, sync: Any) -> None:
        self._sync = sync

    def __getattr__(self, name: str) -> Any:
        if name.startswith("_"):
            raise AttributeError(name)
        attr = getattr(self._sync, name)
        if not callable(attr):
            return attr

        @functools.wraps(attr)
        async def method(*args: Any, **kwargs: Any) -> Any:
            return _wrap(await _call(attr, *args, **kwargs))

        return method


class AsyncCommandHandle(_AsyncProxy):
    """A background command: await wait(), kill(), send_stdin(); async for over its output."""

    _sync: CommandHandle

    async def wait(self, **handlers: Any) -> Any:
        try:
            return await _call(self._sync.wait, **handlers)
        except asyncio.CancelledError:
            self._sync.disconnect()
            raise

    async def disconnect(self) -> None:
        self._sync.disconnect()

    def __aiter__(self) -> AsyncIterator[Any]:
        return self._follow()

    async def _follow(self) -> AsyncIterator[Any]:
        chunks = _AsyncIter(iter(self._sync))
        try:
            async for chunk in chunks:
                yield chunk
        finally:
            self._sync.disconnect()


class AsyncSandboxPaginator(_AsyncProxy):
    """Pages of the account's live sessions: await next_items() while has_next."""


class AsyncSnapshotPaginator(_AsyncProxy):
    """list_snapshots' page: await next_items() while has_next."""


class _AsyncClassOrInstance:
    """A coroutine method on the class (with a sandbox ID) and on an instance, as Sandbox's."""

    def __init__(self, name: str) -> None:
        self._name = name

    def __get__(self, obj: Any, objtype: Any = None) -> Callable[..., Any]:
        target = getattr(Sandbox, self._name) if obj is None else getattr(obj._sync, self._name)

        async def method(*args: Any, **kwargs: Any) -> Any:
            return await _call(target, *args, **kwargs)

        return method


class _AsyncSnapshots:
    """list_snapshots, which answers its paginator at once as list does."""

    def __get__(self, obj: Any, objtype: Any = None) -> Callable[..., "AsyncSnapshotPaginator"]:
        target = Sandbox.list_snapshots if obj is None else obj._sync.list_snapshots
        return lambda *args, **kwargs: AsyncSnapshotPaginator(target(*args, **kwargs))


class AsyncSandbox(_AsyncProxy):
    """A Gregale sandbox session behind E2B's AsyncSandbox names.

    sbx = await AsyncSandbox.create(...), or async with await
    AsyncSandbox.create(...) as sbx to close it on exit. It takes
    Sandbox.create's options; every method Sandbox has is a coroutine here,
    except get_host, get_tcp_address and preview_token, which read what the
    client already holds.
    """

    _sync: Sandbox

    def __init__(self, *args: Any, **kwargs: Any) -> None:
        raise TypeError("use await AsyncSandbox.create(...) or await AsyncSandbox.connect(...)")

    @classmethod
    def _of(cls, sync: Sandbox) -> "AsyncSandbox":
        sbx = cls.__new__(cls)
        sbx._sync = sync
        sbx.files = AsyncFilesystem(sync.files)
        sbx.commands = AsyncCommands(sync.commands)
        sbx.pty = AsyncPty(sync.pty)
        return sbx

    @property
    def sandbox_id(self) -> str:
        return self._sync.sandbox_id

    @classmethod
    async def create(cls, template: Union[str, Template, None] = None, **opts: Any) -> "AsyncSandbox":
        """Creates a session and waits until it runs; Sandbox.create's options."""
        return cls._of(await _call(Sandbox.create, template, on_cancel=_close_started, **opts))

    @classmethod
    async def get_or_create(cls, name: str, template: Union[str, Template, None] = None, **opts: Any) -> "AsyncSandbox":
        """Gregale only: the open session of this name, or a new one; Sandbox.get_or_create.

        A cancelled call leaves the session open under its name: once it is
        set up, another get_or_create may be using it."""
        return cls._of(await _call(Sandbox.get_or_create, name, template, **opts))

    async def set_lifetime(self, lifetime: float) -> None:
        """Gregale only: moves the session's end; Sandbox.set_lifetime."""
        await _call(self._sync.set_lifetime, lifetime)

    @classmethod
    async def create_many(cls, count: int, template: Union[str, Template, None] = None, **opts: Any) -> List["AsyncSandbox"]:
        """Gregale only: count sessions alike in one request; Sandbox.create_many."""
        return [cls._of(s) for s in await _call(Sandbox.create_many, count, template, on_cancel=_close_started, **opts)]

    @classmethod
    async def connect(cls, sandbox_id: str, **opts: Any) -> "AsyncSandbox":
        """Connects to a live session, resuming a paused persistent one."""
        return cls._of(await _call(Sandbox.connect, sandbox_id, **opts))

    @staticmethod
    def list(*args: Any, **opts: Any) -> AsyncSandboxPaginator:
        """The account's live sessions; await next_items() for each page."""
        return AsyncSandboxPaginator(Sandbox.list(*args, **opts))

    kill = _AsyncClassOrInstance("kill")
    get_info = _AsyncClassOrInstance("get_info")
    set_timeout = _AsyncClassOrInstance("set_timeout")
    set_paused_retention = _AsyncClassOrInstance("set_paused_retention")
    pause = _AsyncClassOrInstance("pause")
    beta_pause = _AsyncClassOrInstance("beta_pause")

    async def fork(self, count: int = 1, **opts: Any) -> List["AsyncSandbox"]:
        """Gregale only: count new sessions from this one's memory and /workspace."""
        return [AsyncSandbox._of(s) for s in await _call(self._sync.fork, count, on_cancel=_close_started, **opts)]

    @staticmethod
    async def list_checkpoints(**opts: Any) -> List[CheckpointInfo]:
        """Gregale only: this account's checkpoints, newest first."""
        return await _call(Sandbox.list_checkpoints, **opts)

    @staticmethod
    async def get_checkpoint(name: str, **opts: Any) -> CheckpointInfo:
        """Gregale only: one checkpoint by name or ID."""
        return await _call(Sandbox.get_checkpoint, name, **opts)

    @staticmethod
    async def delete_checkpoint(name: str, **opts: Any) -> bool:
        """Gregale only: deletes a checkpoint; False when there is none."""
        return await _call(Sandbox.delete_checkpoint, name, **opts)

    @staticmethod
    async def delete_snapshot(snapshot_id: str, **opts: Any) -> bool:
        """Deletes a snapshot create_snapshot made; False when there is none."""
        return await _call(Sandbox.delete_snapshot, snapshot_id, **opts)

    list_snapshots = _AsyncSnapshots()

    def get_host(self, port: int) -> str:
        return self._sync.get_host(port)

    def get_tcp_address(self, port: int) -> str:
        return self._sync.get_tcp_address(port)

    def preview_token(self, port: int) -> Optional[str]:
        return self._sync.preview_token(port)

    async def __aenter__(self) -> "AsyncSandbox":
        return self

    async def __aexit__(self, *exc: Any) -> None:
        await self.kill()


class AsyncCommands(_AsyncProxy):
    """sbx.commands: await run(...); background=True answers an AsyncCommandHandle."""

    _sync: Commands


class AsyncPty(_AsyncProxy):
    """sbx.pty: await create(PtySize(...)) answers an AsyncCommandHandle."""

    _sync: Pty


class AsyncFilesystem(_AsyncProxy):
    """sbx.files: Filesystem's methods as coroutines; read(format="stream") answers an async iterator."""


class AsyncWatchHandle(_AsyncProxy):
    """files.watch_dir's handle: await get_new_events() and stop()."""


class AsyncSyncWatch(_AsyncProxy):
    """sync_watch's handle: first, error, await stop()."""


class AsyncVolume:
    """Gregale only: Volume's methods as coroutines (ADR-20261209094558)."""

    @staticmethod
    async def create(name: str, **opts: Any) -> Dict[str, Any]:
        return await _call(Volume.create, name, **opts)

    @staticmethod
    async def get(name: str, **opts: Any) -> Dict[str, Any]:
        return await _call(Volume.get, name, **opts)

    @staticmethod
    async def list(**opts: Any) -> List[Dict[str, Any]]:
        return await _call(Volume.list, **opts)

    @staticmethod
    async def list_versions(name: str, **opts: Any) -> List[Dict[str, Any]]:
        return await _call(Volume.list_versions, name, **opts)

    @staticmethod
    async def publish(name: str, **opts: Any) -> Dict[str, Any]:
        return await _call(Volume.publish, name, **opts)

    @staticmethod
    async def grow(name: str, size_gb: int, **opts: Any) -> Dict[str, Any]:
        return await _call(Volume.grow, name, size_gb, **opts)

    @staticmethod
    async def rollback(name: str, version: str, **opts: Any) -> Dict[str, Any]:
        return await _call(Volume.rollback, name, version, **opts)

    @staticmethod
    async def diff(name: str, from_version: str, to_version: Optional[str] = None, **opts: Any) -> Dict[str, Any]:
        return await _call(Volume.diff, name, from_version, to_version, **opts)

    @staticmethod
    async def list_files(name: str, path: str = "/", **opts: Any) -> List[Dict[str, Any]]:
        return await _call(Volume.list_files, name, path, **opts)

    @staticmethod
    async def read_file(name: str, path: str, **opts: Any) -> bytes:
        return await _call(Volume.read_file, name, path, **opts)

    @staticmethod
    async def write_file(name: str, path: str, data: Union[str, bytes], **opts: Any) -> Dict[str, Any]:
        return await _call(Volume.write_file, name, path, data, **opts)

    @staticmethod
    async def delete_file(name: str, path: str, **opts: Any) -> Dict[str, Any]:
        return await _call(Volume.delete_file, name, path, **opts)

    @staticmethod
    async def move_file(name: str, from_path: str, to_path: str, **opts: Any) -> Dict[str, Any]:
        return await _call(Volume.move_file, name, from_path, to_path, **opts)

    @staticmethod
    async def make_dir(name: str, path: str, **opts: Any) -> Dict[str, Any]:
        return await _call(Volume.make_dir, name, path, **opts)

    @staticmethod
    async def delete(name: str, **opts: Any) -> bool:
        return await _call(Volume.delete, name, **opts)


class AsyncTemplate(Template):
    """Template's builder, with its API calls as coroutines."""

    @staticmethod
    async def build(template: Template, name: str, **opts: Any) -> Dict[str, Any]:  # type: ignore[override]
        return await _call(Template.build, template, name, **opts)

    @staticmethod
    async def assign_tags(target_name: str, tags: Any, **opts: Any) -> Dict[str, Any]:  # type: ignore[override]
        return await _call(Template.assign_tags, target_name, tags, **opts)

    @staticmethod
    async def remove_tags(name: str, tags: Any, **opts: Any) -> None:  # type: ignore[override]
        await _call(Template.remove_tags, name, tags, **opts)

    @staticmethod
    async def get_tags(name: str, **opts: Any) -> List[Dict[str, Any]]:  # type: ignore[override]
        return await _call(Template.get_tags, name, **opts)

    @staticmethod
    async def list_builds(name: str, **opts: Any) -> List[Dict[str, Any]]:  # type: ignore[override]
        return await _call(Template.list_builds, name, **opts)

    @staticmethod
    async def list(**opts: Any) -> List[Dict[str, Any]]:  # type: ignore[override]
        return await _call(Template.list, **opts)

    @staticmethod
    async def exists(name: str, **opts: Any) -> bool:  # type: ignore[override]
        return await _call(Template.exists, name, **opts)

    @staticmethod
    async def delete(name: str, **opts: Any) -> bool:  # type: ignore[override]
        return await _call(Template.delete, name, **opts)
