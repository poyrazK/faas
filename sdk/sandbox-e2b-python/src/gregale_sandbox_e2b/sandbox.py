"""Sandbox: an E2B-style handle on a Gregale sandbox session
(ADR-20261027090013 §12).

Written from E2B's public documentation; code moves by changing the import
and the API key.
"""

from __future__ import annotations

import contextlib
import json
import math
import re
import secrets
from concurrent.futures import ThreadPoolExecutor
from dataclasses import dataclass, field
from datetime import datetime
from enum import Enum
from typing import Any, Callable, Dict, List, Optional, Sequence, Tuple, Union
from urllib.parse import quote, urlsplit

from .api import Api, ApiError, Transport, to_sandbox_error
from .code import CodeInterpreter, Context, Execution
from .commands import Commands, Pty
import time

from .connection import PAUSED, Connection, parse_time
from .errors import (
    CommandExitException,
    InvalidArgumentException,
    NotFoundException,
    SandboxException,
    SandboxNotFoundException,
    TimeoutException,
    UnsupportedException,
)
from .filesystem import WORKSPACE, Filesystem, workspace_relative
from . import volume as volume_module
from .sync import SyncResult, sync_workspace
from .syncrun import RunSyncedResult, run_synced
from .wsync import Selected as SyncSelected
from .syncwatch import SyncWatch, watch_workspace
from .template import Template, resolve_template
from .transfer import TransferResult, transfer

#: The harness presets a template name may be.
PRESETS = {"codex", "opencode", "claude-code", "code-interpreter", "desktop"}
#: Template names E2B code commonly passes for the stock image.
DEFAULT_TEMPLATES = {"base", "default"}

#: The sandbox browser's command and DevTools port (ADR-20261201180101 §1),
#: and the longest browser() waits for it to start.
BROWSER_CMD = "gregale-browser"
BROWSER_CDP_PORT = 9222
# BROWSER_ACTION_POLL_S is each long poll for a browser action's end.
BROWSER_ACTION_POLL_S = 20
BROWSER_START_MAX_S = 120

#: How get_or_create says its session is still being set up
#: (ADR-20261224200000 amendment 2): the label holds a value of that call's
#: own, and the file gets it once the setup is done. All the SDKs use them.
SETUP_LABEL = "gregale-workspace"
SETUP_FILE = f"{WORKSPACE}/.gregale-workspace"

_SANDBOX_ID = re.compile(r"^[0-9a-f-]{36}$")
_LIVE = {"queued", "starting", "ready", "frozen"}
#: Sessions Sandbox.list shows: running ones and paused persistent ones.
_LISTED = _LIVE | PAUSED


class SandboxState(str, Enum):
    RUNNING = "running"
    PAUSED = "paused"


@dataclass
class SandboxInfo:
    sandbox_id: str
    template_id: str
    metadata: Dict[str, str]
    started_at: datetime
    end_at: datetime
    state: SandboxState
    cpu_count: int
    memory_mb: int
    name: Optional[str] = None


@dataclass
class SandboxQuery:
    metadata: Optional[Dict[str, str]] = None
    state: Optional[List[SandboxState]] = None


@dataclass
class _ApiOpts:
    api_key: Optional[str] = None
    api_base: Optional[str] = None
    request_timeout: Optional[float] = None
    transport: Optional[Transport] = None

    def api(self) -> Api:
        return Api(self.api_key, self.api_base, self.request_timeout, self.transport)


def _info(view: Dict[str, Any]) -> SandboxInfo:
    ram = int(view.get("ram_mb", 0))
    return SandboxInfo(
        sandbox_id=view["id"],
        template_id=view.get("template") or view.get("preset", ""),
        metadata=dict(view.get("labels") or {}),
        started_at=parse_time(view["created_at"]),
        end_at=parse_time(view["expires_at"]),
        state=SandboxState.PAUSED if view.get("state") == "frozen" or view.get("state") in PAUSED else SandboxState.RUNNING,
        cpu_count=int(view.get("vcpu") or 0) or max(1, round(ram / 1024)),
        memory_mb=ram,
        name=view.get("name") or None,
    )


@dataclass
class SandboxMetrics:
    """One sampling interval of a running session (E2B's SandboxMetrics).
    cpu_used_pct is CPU time as a share of the session's vCPUs (100 = all
    busy); mem_used is private memory in bytes; disk_used and disk_total are
    /workspace's filesystem at the guest's last answer, 0 before one."""

    timestamp: datetime
    cpu_used_pct: float
    cpu_count: int
    mem_used: int
    mem_total: int
    disk_used: int
    disk_total: int


def _metrics_from(stats: Dict[str, Any], start: Optional[datetime], end: Optional[datetime]) -> List[SandboxMetrics]:
    """Maps live stats (ADR-20261214155209 §2) to metrics within [start, end]."""
    disk = stats.get("disk") or {}
    out = []
    for s in stats.get("history") or []:
        m = SandboxMetrics(
            timestamp=parse_time(s["at"]),
            cpu_used_pct=float(s.get("cpu_percent", 0)),
            cpu_count=int(stats.get("vcpus", 0)),
            mem_used=int(s.get("memory_bytes", 0)),
            mem_total=int(stats.get("memory_limit_mb", 0)) * 1024 * 1024,
            disk_used=int(disk.get("used_bytes", 0)),
            disk_total=int(disk.get("total_bytes", 0)),
        )
        if (start is None or m.timestamp >= start) and (end is None or m.timestamp <= end):
            out.append(m)
    return out


def _is_live(view: Dict[str, Any]) -> bool:
    return view.get("state") in _LIVE and not view.get("close_requested_at")


def _resume_if_paused(conn: Connection, accept_older_volume_versions: bool = False) -> None:
    """Asks for a paused persistent session's resume; wait_ready then waits for it, or raises if it is refused."""
    if conn.read().get("state") in ("paused", "pausing"):
        conn.resume_asked = True
        conn.control("POST", "/resume", json_body={"accept_older_volume_versions": True} if accept_older_volume_versions else {})


def _pause_body(mode: Optional[str], keep_memory: Optional[bool]) -> Dict[str, Any]:
    """The pause request of E2B's mode, or of its older keep_memory."""
    if mode is not None and keep_memory is not None:
        raise InvalidArgumentException("pass mode or keep_memory, not both")
    if mode is None and keep_memory is not None:
        mode = "full" if keep_memory else "filesystem"
    if mode not in (None, "full", "filesystem"):
        raise InvalidArgumentException(f'mode must be "full" or "filesystem"; got {mode!r}')
    return {"mode": mode} if mode else {}


def _check_id(sandbox_id: str) -> None:
    if not _SANDBOX_ID.match(sandbox_id):
        raise InvalidArgumentException(f'"{sandbox_id}" is not a Gregale sandbox ID')


class SandboxPaginator:
    """Pages of the account's live sessions, newest first."""

    def __init__(self, opts: _ApiOpts, query: Optional[SandboxQuery], limit: Optional[int]) -> None:
        self._api = opts.api()
        self._query = query or SandboxQuery()
        self._limit = limit or 100
        self._before: Optional[str] = None
        self._done = False

    @property
    def has_next(self) -> bool:
        return not self._done

    def next_items(self) -> List[SandboxInfo]:
        if self._done:
            return []
        params: Dict[str, Any] = {"limit": self._limit, "before": self._before}
        states = self._query.state
        # A paused session is frozen or paused (persistent): filtered here.
        if states and len(states) == 1 and states[0] == SandboxState.RUNNING:
            params["state"] = "ready"
        if self._query.metadata:
            params["selector"] = ",".join(f"{k}={v}" for k, v in self._query.metadata.items())
        try:
            page = self._api.control("GET", "/v1/sandboxes", query=params)
        except ApiError as err:
            raise to_sandbox_error(err, "Sandbox.list") from err
        self._before = page.get("next_before") or None
        self._done = not self._before
        infos = [_info(v) for v in page.get("items", []) if v.get("state") in _LISTED and not v.get("close_requested_at")]
        return [i for i in infos if not states or i.state in states]


class _ClassOrInstance:
    """A method that works on the class (with a sandbox ID) and on an instance."""

    def __init__(self, on_instance: Callable[..., Any], on_class: Callable[..., Any]) -> None:
        self._on_instance = on_instance
        self._on_class = on_class

    def __get__(self, obj: Any, objtype: Any = None) -> Callable[..., Any]:
        if obj is None:
            return lambda *a, **k: self._on_class(objtype, *a, **k)
        return lambda *a, **k: self._on_instance(obj, *a, **k)


class Sandbox:
    """A Gregale sandbox session behind E2B's names.

    Sandbox(...) and Sandbox.create(...) both create a session and wait
    until it runs. Use it as a context manager to close it on exit.
    """

    def __init__(
        self,
        template: Union[str, Template, None] = None,
        timeout: Optional[float] = None,
        metadata: Optional[Dict[str, str]] = None,
        envs: Optional[Dict[str, str]] = None,
        allow_internet_access: Optional[bool] = None,
        api_key: Optional[str] = None,
        api_base: Optional[str] = None,
        request_timeout: Optional[float] = None,
        *,
        image: Optional[str] = None,
        network: Optional[str] = None,
        allow: Optional[List[str]] = None,
        deny: Optional[List[str]] = None,
        egress_proxy: Optional[str] = None,
        credentials: Optional[List[Dict[str, Any]]] = None,
        ram_mb: Optional[int] = None,
        lifetime: Optional[float] = None,
        ports: Optional[List[int]] = None,
        port_visibility: str = "private",
        snapshot_id: Optional[str] = None,
        folders: Optional[Dict[str, str]] = None,
        kind: Optional[str] = None,
        volume_gb: Optional[int] = None,
        vcpu: Optional[int] = None,
        lifecycle: Optional[Dict[str, Any]] = None,
        resolution: Optional[Tuple[int, int]] = None,
        checkpoint: Optional[str] = None,
        volumes: Optional[List["VolumeAttach"]] = None,
        browser: bool = False,
        browser_profile: Optional[str] = None,
        browser_profile_mode: Optional[str] = None,
        browser_profile_org: Optional[str] = None,
        record: bool = False,
        docker: bool = False,
        registry_credentials: Optional[Dict[str, Any]] = None,
        mcp: Optional[Dict[str, Any]] = None,
        max_actions: Optional[int] = None,
        locale: Optional[str] = None,
        timezone: Optional[str] = None,
        geolocation: Optional[Tuple[float, ...]] = None,
        device: Optional[str] = None,
        viewport: Optional[Tuple[float, ...]] = None,
        mobile: bool = False,
        user_agent: Optional[str] = None,
        capture_bodies: bool = False,
        allow_payment_frames: bool = False,
        dialogs: Optional[str] = None,
        request_rules: Optional[List[Dict[str, Any]]] = None,
        block_resource_types: Optional[List[str]] = None,
        storage_state: Optional[Union[Dict[str, Any], str, bytes]] = None,
        name: Optional[str] = None,
        ready_timeout: float = 120.0,
        transport: Optional[Transport] = None,
        _conn: Optional[Connection] = None,
        _get_or_create: bool = False,
    ) -> None:
        self._port_visibility = port_visibility
        self._ports: Dict[int, Dict[str, Any]] = {}
        if _conn is not None:
            self._attach(_conn)
            return
        connection = {"api_key": api_key, "api_base": api_base, "request_timeout": request_timeout, "transport": transport}
        body = _create_body(
            resolve_template(template, connection),
            image=image,
            allow=allow,
            deny=deny,
            timeout=timeout,
            metadata=metadata,
            allow_internet_access=allow_internet_access,
            network=network,
            egress_proxy=egress_proxy,
            credentials=credentials,
            ram_mb=ram_mb,
            lifetime=lifetime,
            snapshot_id=snapshot_id,
            kind=kind,
            volume_gb=volume_gb,
            vcpu=vcpu,
            lifecycle=lifecycle,
            resolution=resolution,
            checkpoint=checkpoint,
            volumes=volumes,
            locale=locale,
            timezone=timezone,
            geolocation=geolocation,
            device=device,
            viewport=viewport,
            mobile=mobile,
            user_agent=user_agent,
        )
        body["browser"] = True if browser else None
        if capture_bodies and not browser:
            raise InvalidArgumentException("capture_bodies needs browser=True")
        body["capture_bodies"] = True if capture_bodies else None
        # ADR-20261128180713 §4: agents may type into payment providers' frames.
        if allow_payment_frames and not browser:
            raise InvalidArgumentException("allow_payment_frames needs browser=True")
        body["allow_payment_frames"] = True if allow_payment_frames else None
        # ADR-20261206152828 §2: how the browser answers pages' JavaScript
        # dialogs; unset is OK on alerts and Cancel on questions. A
        # Playwright script that answers its own dialogs wants "leave".
        if dialogs is not None and dialogs not in ("accept", "dismiss", "leave"):
            raise InvalidArgumentException("dialogs is 'accept', 'dismiss' or 'leave'")
        if dialogs and not browser:
            raise InvalidArgumentException("dialogs needs browser=True")
        body["dialogs"] = dialogs or None
        # Gregale only (ADR-20261214102716): request rules from the
        # browser's first page, as the API takes them (block, modify, mock).
        if (request_rules or block_resource_types) and not browser:
            raise InvalidArgumentException("request_rules and block_resource_types need browser=True")
        body["request_rules"] = list(request_rules) if request_rules else None
        body["block_resource_types"] = list(block_resource_types) if block_resource_types else None
        # ADR-20261206194509: logins loaded once the browser runs, on top
        # of a browser_profile's; they are not part of the create request.
        if storage_state is not None and not browser:
            raise InvalidArgumentException("storage_state needs browser=True")
        if not browser_profile and (browser_profile_org or browser_profile_mode):
            raise InvalidArgumentException("browser_profile_org and browser_profile_mode need browser_profile")
        body["browser_profile"] = (
            {
                "name": browser_profile,
                **({"mode": browser_profile_mode} if browser_profile_mode else {}),
                **({"org": browser_profile_org} if browser_profile_org else {}),
            }
            if browser_profile
            else None
        )
        body["record"] = True if record else None
        # ADR-20261207161113 §1: Docker Engine runs in the session.
        body["docker"] = True if docker else None
        # ADR-20261207161113 §12: {"project": slug, "registries": [hosts]};
        # the session sees placeholders, never the stored password.
        body["registry_credentials"] = registry_credentials or None
        # ADR-20261231093237: {"servers": [{"name", "integration", "path",
        # "tools"}], "calls_per_day": n}. The credential stays outside.
        if mcp and "servers" not in mcp:
            raise UnsupportedException("mcp", "E2B's ready-made MCP servers are not available; name your own with "
                                       'mcp={"servers": [{"name", "integration", "path", "tools"}]}')
        body["mcp"] = mcp or None
        body["max_actions"] = max_actions or None
        # ADR-20261224200000 §1: a name is unique among the open sessions.
        body["name"] = name or None
        body["get_or_create"] = True if _get_or_create else None
        setup = None
        if _get_or_create and (envs or ports or folders or storage_state is not None):
            setup = secrets.token_hex(8)
            labels = metadata
            source = body.get("checkpoint")
            if labels is None and source:
                # A checkpoint's own labels apply only when the request has none.
                labels = Sandbox.get_checkpoint(source, **connection).labels
            body["labels"] = {**(labels or {}), SETUP_LABEL: setup}
        api = _ApiOpts(api_key, api_base, request_timeout, transport).api()
        try:
            view = api.control("POST", "/v1/sandboxes", json_body=body)
        except ApiError as err:
            raise to_sandbox_error(err, "Sandbox.get_or_create" if _get_or_create else "Sandbox.create") from err
        self._attach(Connection(api, view["id"], None, ready_timeout))
        if view.get("reused"):
            # Someone else's work may be in it: a failure never closes it.
            _resume_if_paused(self._conn)
            self._conn.wait_ready()
            pending = (view.get("labels") or {}).get(SETUP_LABEL)
            if pending:
                self._wait_for_setup(pending)
            self._load_ports()
            return
        try:
            self._start(envs, ports, storage_state, folders)
            if setup:
                self.files.write(SETUP_FILE, setup)
        except BaseException:
            # With nothing to set up, another get_or_create may already work
            # in it. Otherwise the others are still waiting, and a half-made
            # session under the name would only make them wait in vain.
            if setup or not _get_or_create:
                _kill_quietly([self])
            raise

    def _wait_for_setup(self, setup: str) -> None:
        """Waits until the get_or_create that started the session has set it up."""
        deadline = time.monotonic() + self._conn.ready_timeout
        delay = 0.25
        while True:
            try:
                if self.files.read(SETUP_FILE) == setup:
                    return
            except NotFoundException:
                pass
            if time.monotonic() >= deadline:
                raise TimeoutException(
                    f"sandbox {self.sandbox_id} is still being set up by the get_or_create that started it, or that call "
                    "stopped partway: close it to start again, or use it as it is with Sandbox.connect"
                )
            time.sleep(delay)
            delay = min(delay * 2, 2.0)
            # Raises once the call that started it has given up and closed it.
            self._conn.wait_ready()

    def _start(
        self,
        envs: Optional[Dict[str, str]],
        ports: Optional[List[int]],
        storage_state: Optional[Union[Dict[str, Any], str, bytes]] = None,
        folders: Optional[Dict[str, str]] = None,
    ) -> None:
        """Waits until a new session runs, then sets its envs, folders and
        ports and loads its storage state."""
        self._conn.wait_ready()
        # The envs are set in the session, so a later connect sees them.
        if envs:
            self.set_envs(envs)
        for path, saved in (folders or {}).items():
            self.mount_folder(saved, path)
        for port in ports or []:
            self.expose_port(port)
        if storage_state is not None:
            self.browser_load_storage_state(storage_state)

    def _attach(self, conn: Connection) -> None:
        self._conn = conn
        self.sandbox_id = conn.sandbox_id
        self.files = Filesystem(conn)
        self.commands = Commands(conn)
        self.pty = Pty(self.commands)
        self._code = CodeInterpreter(conn)

    @classmethod
    def create(cls, template: Union[str, Template, None] = None, **opts: Any) -> "Sandbox":
        """Creates a session and waits until it runs.

        template is a preset (codex, opencode, claude-code), "base" for the
        default preset, the name of a template built with
        `gregale sandbox template publish`, or a Template(), which is built
        the first time its content is used and reused after that. image (Gregale only) boots an OCI
        image instead; its first pull can take minutes, so raise
        ready_timeout. allow and deny (Gregale only) are domain rules for the
        web network, in force from the start. timeout is the idle time in
        seconds before the session freezes. kind="persistent" keeps the
        session's memory and /workspace volume (volume_gb) across pauses:
        pause() stops it and connect() resumes it; it has no lifetime.
        folders (Gregale only) maps directories inside /workspace to ids
        from snapshot_folder; each is this session's own writable copy.
        """
        return cls(template, **opts)

    @classmethod
    def get_or_create(cls, name: str, template: Union[str, Template, None] = None, **opts: Any) -> "Sandbox":
        """Gregale only: the account's open session named name, or a new one.

        Two calls at once get the same session. create's options shape only a
        new session: an open one is returned as it is, resumed first when it
        is paused. A name is 1-63 lowercase letters, digits and inner
        hyphens, and is free again once its session is closed.

        A session another get_or_create is still setting up (envs, folders,
        ports, storage_state) is returned once that is done; if it is not
        within ready_timeout, or that call failed, this one raises. A new
        session with any of those gets the label gregale-workspace and the
        file /workspace/.gregale-workspace for that.
        """
        if not name:
            raise InvalidArgumentException("get_or_create needs a name")
        return cls(template, name=name, _get_or_create=True, **opts)

    @classmethod
    def create_many(
        cls,
        count: int,
        template: Union[str, Template, None] = None,
        *,
        envs: Optional[Dict[str, str]] = None,
        ports: Optional[List[int]] = None,
        port_visibility: str = "private",
        folders: Optional[Dict[str, str]] = None,
        name: Optional[str] = None,
        ready_timeout: float = 120.0,
        api_key: Optional[str] = None,
        api_base: Optional[str] = None,
        request_timeout: Optional[float] = None,
        transport: Optional[Transport] = None,
        **opts: Any,
    ) -> List["Sandbox"]:
        """Gregale only: creates count sessions alike in one request.

        It takes create's options and waits until every session runs. The
        batch is admitted whole or not at all, so a plan cap reached partway
        starts none; if a session then fails to start, every session of the
        batch is closed and the error is raised. A name names them name-1,
        name-2 and so on.
        """
        if not isinstance(count, int) or isinstance(count, bool) or count < 1:
            raise InvalidArgumentException("count must be a whole number of at least 1")
        storage_state = opts.pop("storage_state", None)
        if storage_state is not None and not opts.get("browser"):
            raise InvalidArgumentException("storage_state needs browser=True")
        connection = {"api_key": api_key, "api_base": api_base, "request_timeout": request_timeout, "transport": transport}
        body = {**_create_body(resolve_template(template, connection), **opts), "name": name or None, "count": count}
        api = _ApiOpts(api_key, api_base, request_timeout, transport).api()
        try:
            page = api.control("POST", "/v1/sandboxes:batch_create", json_body=body)
        except ApiError as err:
            raise to_sandbox_error(err, "Sandbox.create_many") from err
        sandboxes = [
            cls(port_visibility=port_visibility, _conn=Connection(api, view["id"], None, ready_timeout))
            for view in page["sandboxes"]
        ]
        try:
            # Side by side: mounting a folder copies it into each session.
            with ThreadPoolExecutor(min(len(sandboxes), 16) or 1) as pool:
                starts = [pool.submit(sandbox._start, envs, ports, storage_state, folders) for sandbox in sandboxes]
            for start in starts:
                start.result()
        except BaseException:
            _kill_quietly(sandboxes)
            raise
        return sandboxes

    @classmethod
    def connect(
        cls,
        sandbox_id: str,
        api_key: Optional[str] = None,
        api_base: Optional[str] = None,
        request_timeout: Optional[float] = None,
        *,
        envs: Optional[Dict[str, str]] = None,
        port_visibility: str = "private",
        ready_timeout: float = 120.0,
        transport: Optional[Transport] = None,
        accept_older_volume_versions: bool = False,
    ) -> "Sandbox":
        """Connects to a live session; its token is re-minted with your API key.

        A paused persistent session is resumed first, as E2B's connect does.
        Gregale only: accept_older_volume_versions resumes a paused session
        whose named volume's newer copy was lost with its node from the
        volume's newest stored version, without its memory; without it that
        resume raises VolumeVersionBehindException (ADR-20261209094558
        amendment 1).
        """
        _check_id(sandbox_id)
        conn = Connection(_ApiOpts(api_key, api_base, request_timeout, transport).api(), sandbox_id, envs, ready_timeout)
        _resume_if_paused(conn, accept_older_volume_versions)
        conn.wait_ready()
        sandbox = cls(_conn=conn, port_visibility=port_visibility)
        sandbox._load_ports()
        return sandbox

    @staticmethod
    def list(
        query: Optional[SandboxQuery] = None,
        limit: Optional[int] = None,
        api_key: Optional[str] = None,
        api_base: Optional[str] = None,
        request_timeout: Optional[float] = None,
        transport: Optional[Transport] = None,
    ) -> SandboxPaginator:
        return SandboxPaginator(_ApiOpts(api_key, api_base, request_timeout, transport), query, limit)

    def __enter__(self) -> "Sandbox":
        return self

    def __exit__(self, *exc: Any) -> None:
        self.kill()

    # kill, get_info and set_timeout work on the class with a sandbox ID, as
    # in Sandbox.kill(sandbox_id), and on an instance.

    def _kill(self) -> bool:
        """Closes the session; its VM and workspace go with it. False when it was gone."""
        try:
            self._conn.control("DELETE", "")
            gone = True
        except NotFoundException:
            gone = False
        # A closed session's public TCP ports may go to another session.
        self._ports.clear()
        return gone

    @staticmethod
    def _kill_by_id(cls: Any, sandbox_id: str, **opts: Any) -> bool:
        _check_id(sandbox_id)
        return cls(_conn=Connection(_ApiOpts(**opts).api(), sandbox_id))._kill()

    kill = _ClassOrInstance(_kill, _kill_by_id)

    def _get_info(self) -> SandboxInfo:
        return _info(self._conn.read())

    @staticmethod
    def _get_info_by_id(cls: Any, sandbox_id: str, **opts: Any) -> SandboxInfo:
        _check_id(sandbox_id)
        return _info(Connection(_ApiOpts(**opts).api(), sandbox_id).read())

    get_info = _ClassOrInstance(_get_info, _get_info_by_id)

    def _set_timeout(self, timeout: float) -> None:
        """Changes the idle time, in seconds, before the session freezes."""
        self._conn.control("PATCH", "", json_body={"idle_timeout_s": math.ceil(timeout)})

    @staticmethod
    def _set_timeout_by_id(cls: Any, sandbox_id: str, timeout: float, **opts: Any) -> None:
        _check_id(sandbox_id)
        cls(_conn=Connection(_ApiOpts(**opts).api(), sandbox_id))._set_timeout(timeout)

    set_timeout = _ClassOrInstance(_set_timeout, _set_timeout_by_id)

    def _set_paused_retention(self, paused_retention: Optional[int]) -> None:
        """Sets how long a persistent session stays paused before it is
        deleted: 1 hour to 100 years, in seconds. None keeps it until it is
        killed, as in E2B (100 years here). A paused session's clock starts
        again from this call; a running one takes it at its next pause."""
        seconds = PAUSED_RETENTION_MAX if paused_retention is None else _paused_retention("paused_retention", paused_retention)
        self._conn.control("PATCH", "", json_body={"paused_retention_s": seconds})

    @staticmethod
    def _set_paused_retention_by_id(cls: Any, sandbox_id: str, paused_retention: Optional[int], **opts: Any) -> None:
        _check_id(sandbox_id)
        cls(_conn=Connection(_ApiOpts(**opts).api(), sandbox_id))._set_paused_retention(paused_retention)

    set_paused_retention = _ClassOrInstance(_set_paused_retention, _set_paused_retention_by_id)

    def set_lifetime(self, lifetime: float) -> None:
        """Gregale only: moves the session's end to lifetime seconds after its
        start, within the plan's longest. A persistent session has none."""
        self._conn.control("PATCH", "", json_body={"lifetime_s": math.ceil(lifetime)})

    def run_code(self, code: str, **opts: Any) -> Execution:
        """Runs code in a code context's Jupyter kernel.

        The session must come from template "code-interpreter". Variables and
        imports persist between runs of one context. Takes E2B's language,
        context, on_stdout, on_stderr, on_result, on_error, timeout and
        request_timeout.
        """
        return self._code.run_code(code, **opts)

    def create_code_context(self, cwd: Optional[str] = None, language: Optional[str] = None, request_timeout: Optional[float] = None) -> Context:
        """Creates a code context: its own kernel, in cwd (default /workspace)."""
        return self._code.create_code_context(cwd, language, request_timeout)

    def list_code_contexts(self, request_timeout: Optional[float] = None) -> List[Context]:
        return self._code.list_code_contexts(request_timeout)

    def restart_code_context(self, context: Any, request_timeout: Optional[float] = None) -> None:
        self._code.restart_code_context(context, request_timeout)

    def remove_code_context(self, context: Any, request_timeout: Optional[float] = None) -> None:
        self._code.remove_code_context(context, request_timeout)

    def set_envs(self, envs: Dict[str, str], request_timeout: Optional[float] = None) -> List[str]:
        """Gregale only: replaces the session's environment.

        Every later command gets it under its own envs. It is kept in the
        session's memory, not stored; an empty dict clears it. Returns the
        names now set.
        """
        return list(self._conn.json("PUT", "/env", json_body={"env": envs}, timeout=request_timeout)["names"])

    def update_network(
        self,
        allow: Optional[List[str]] = None,
        deny: Optional[List[str]] = None,
        credentials: Optional[List[Dict[str, Any]]] = None,
        request_timeout: Optional[float] = None,
    ) -> Dict[str, Any]:
        """Gregale only: changes the session's domain rules or brokered
        credentials while it lives (ADR-20261210094342).

        allow and deny replace the session's rules whole when either is
        given; credentials replace its credentials whole, and [] removes
        them. What is not given is kept. A running session applies the
        change before this returns, cutting connections to addresses it no
        longer allows; a paused one takes it when it resumes. Returns the
        change: revision, applied ("live" or "next_start"), network and
        credentials.
        """
        body: Dict[str, Any] = {}
        if allow is not None or deny is not None:
            body["network"] = {"allow": list(allow or []), "deny": list(deny or [])}
        if credentials is not None:
            body["credentials"] = list(credentials)
        if not body:
            raise InvalidArgumentException("give allow, deny or credentials")
        # The control plane waits up to 20 s for the session to apply it.
        return self._conn.control("PATCH", "/network", json_body=body, timeout=request_timeout or 30.0)

    def browser_request_rules(self) -> Dict[str, Any]:
        """Gregale only: the browser's request rules (ADR-20261214102716)
        and, while it runs, each rule's hits: request_rules,
        block_resource_types, revision, applied_revision and hits."""
        return self._conn.control("GET", "/browser/request-rules", timeout=30.0)

    def set_browser_request_rules(
        self,
        request_rules: Optional[List[Dict[str, Any]]] = None,
        block_resource_types: Optional[List[str]] = None,
    ) -> Dict[str, Any]:
        """Gregale only: replaces the running browser's request rules; with
        neither argument it clears them (ADR-20261214102716).

        Each rule is {id, url (a glob: ** anything, * anything but /),
        resource_types, methods, action} and, for action "modify",
        set_headers, remove_headers or redirect_url; for "mock", status,
        headers and one of body, body_base64 or body_path. A mock answers
        only hosts the session's network allows. applied_revision below
        revision means the browser takes them once its queued actions end.
        """
        body: Dict[str, Any] = {}
        if request_rules:
            body["request_rules"] = list(request_rules)
        if block_resource_types:
            body["block_resource_types"] = list(block_resource_types)
        return self._conn.control("PUT", "/browser/request-rules", json_body=body, timeout=30.0)

    def is_running(self) -> bool:
        try:
            return _is_live(self._conn.read())
        except NotFoundException:
            return False

    def _pause(self, mode: Optional[str] = None, keep_memory: Optional[bool] = None) -> bool:
        """Pauses a persistent session: its memory and /workspace are kept and
        Sandbox.connect resumes it (ADR-20261122132055). Returns once it is
        paused; False when it already was. An ephemeral session cannot pause:
        it freezes on its own when idle.

        mode="filesystem" keeps the files alone: it pauses faster, whatever
        the session's memory, and its processes start again on resume.
        keep_memory=False is E2B's older spelling of it.
        """
        body = _pause_body(mode, keep_memory)
        view = self._conn.read()
        if view.get("kind") != "persistent":
            raise UnsupportedException(
                "pause",
                'idle sessions freeze on their own and resume on the next call; create the session with kind="persistent" to pause it and keep its memory',
            )
        if view.get("state") == "paused":
            return False
        self._conn.control("POST", "/pause", json_body=body)
        deadline = time.monotonic() + self._conn.ready_timeout
        delay = 0.25
        while True:
            now = self._conn.read()
            state = now.get("state")
            if state == "paused":
                return True
            if state not in PAUSED and state not in ("ready", "frozen"):
                outcome = now.get("outcome") or {}
                code = f" ({outcome['code']})" if outcome.get("code") else ""
                raise SandboxNotFoundException(f"sandbox {self.sandbox_id} is {state}{code}")
            if time.monotonic() >= deadline:
                raise TimeoutException(f"sandbox {self.sandbox_id} did not pause within {self._conn.ready_timeout:g} s")
            time.sleep(delay)
            delay = min(delay * 2, 2.0)

    @staticmethod
    def _pause_by_id(
        cls: Any, sandbox_id: str, mode: Optional[str] = None, keep_memory: Optional[bool] = None, **opts: Any
    ) -> bool:
        _check_id(sandbox_id)
        return cls(_conn=Connection(_ApiOpts(**opts).api(), sandbox_id))._pause(mode, keep_memory)

    pause = _ClassOrInstance(_pause, _pause_by_id)
    beta_pause = _ClassOrInstance(_pause, _pause_by_id)

    def fork(
        self,
        count: int = 1,
        *,
        kind: Optional[str] = None,
        metadata: Optional[Dict[str, str]] = None,
        ready_timeout: Optional[float] = None,
        name: Optional[str] = None,
    ) -> List["Sandbox"]:
        """Gregale only: starts count new sessions from this one's memory and
        /workspace as they are now, and waits until they run.

        A running session is captured without stopping; a paused one forks
        from its pause. Forks are ephemeral unless kind="persistent"; their
        labels are the source's unless metadata is given. name names the fork
        among the account's open sessions, or several forks name-1, name-2 and
        so on; if one of the names is taken, no fork starts. If a fork then fails
        to start, every fork of the call is closed and the error is raised.
        """
        res = self._conn.control("POST", "/fork", json_body={"count": count, "name": name or None, "kind": kind, "labels": metadata})
        forks = [
            type(self)(
                _conn=Connection(self._conn.api, v["id"], None, ready_timeout or self._conn.ready_timeout),
                port_visibility=self._port_visibility,
            )
            for v in res["forks"]
        ]
        try:
            for f in forks:
                f._conn.wait_ready()
        except BaseException:
            # The caller never gets their ids: left open, they would run on
            # and keep their names.
            _kill_quietly(forks)
            raise
        return forks

    def expose_port(self, port: int, visibility: Optional[str] = None, tcp: Optional[bool] = None, allowed_ips: Optional[List[str]] = None) -> str:
        """Exposes a port at its preview URL and answers its host.

        A private port's preview token is what preview_token(port) returns.

        tcp=True also gives the port a public TCP port on the edge, for
        Postgres, Redis or SSH (get_tcp_address(port) answers it); tcp=False
        gives it up. Left out, a TCP port the port holds is kept. A public
        TCP port is open to anyone who knows its address, whatever the
        visibility; a paused session refuses its connections until it
        resumes.

        allowed_ips lets only these client addresses or CIDR ranges reach
        the port, over its preview and its TCP port; a private port still
        needs its token. Left out, the port keeps its list; [] removes it. A
        network with IPv6 needs its IPv6 range in the list too.
        """
        body: Dict[str, Any] = {"port": port, "visibility": visibility or self._port_visibility}
        if tcp is not None:
            body["tcp"] = tcp
        if allowed_ips is not None:
            body["allowed_ips"] = list(allowed_ips)
        view = self._conn.control("POST", "/ports", json_body=body)
        self._ports[port] = view
        if allowed_ips and not view.get("allowed_ips"):
            # An apid that ignores allowed_ips leaves the port open.
            raise SandboxException(f"this Gregale did not restrict sandbox port {port} to allowed_ips; the port stays exposed without the restriction")
        if tcp is True and not view.get("tcp_address"):
            raise SandboxException(f"this Gregale gives sandbox port {port} no public TCP port; the port stays exposed at its preview URL")
        if tcp is False and view.get("tcp_address"):
            # An apid that ignores tcp keeps the port open to anyone.
            raise SandboxException(f"this Gregale did not give up sandbox port {port}'s public TCP port {view['tcp_address']}")
        return urlsplit(view["url"]).netloc

    def get_tcp_address(self, port: int) -> str:
        """The public TCP address (host:port) of a port exposed with tcp=True.

        An IPv6 host comes in brackets. It is valid while the session runs:
        once it ends, the public port may go to another session.
        """
        address = (self._ports.get(port) or {}).get("tcp_address")
        if not address:
            raise SandboxException(f"sandbox port {port} has no public TCP port: call sandbox.expose_port({port}, tcp=True) first")
        return str(address)

    def sync(
        self,
        local_dir: str,
        *,
        to: Optional[str] = None,
        direction: str = "both",
        on_conflict: str = "fail",
        dry_run: bool = False,
        allow_deletes: bool = False,
        merge: bool = True,
        state_dir: Optional[str] = None,
        only: Optional[Sequence[Union[str, SyncSelected]]] = None,
    ) -> SyncResult:
        """Gregale only: keeps local_dir and a /workspace directory (to, default
        /workspace) in step, three-way against the base the last sync agreed
        on, which the gregale CLI shares (ADR-20261218140941).

        direction is both, push or pull. A text file edited on both sides is
        merged when the edits are on different lines (merge=False makes it a
        conflict), and local files a sync replaces are kept for a week:
        undo_sync(local_dir, from_id=result.kept_as) brings them back. Any
        other path changed on both sides is a conflict: on_conflict fail (default) reports it in the result and
        changes nothing; local or remote picks a side; keep-both keeps the
        sandbox's copy as <path>.remote-conflict. A sync that would lose more
        than 50 files on one side, or over a quarter of the synced files,
        changes nothing and reports them in held_deletes unless allow_deletes
        is set. dry_run plans only. only syncs just these paths, each a file or
        a directory with everything under it, and lists the others that differ
        in left_out; SyncSelected(path, version) with the version a dry run
        planned raises if the sandbox changed the file since. Ignores
        node_modules/ and the like and what Git ignores there (.gitignore
        files, also those above local_dir in its repository, and the user's
        own exclude lists), and .gregaleignore files likewise; .git is never
        synced. An edit to a
        large file sends only the chunks around it; a sync holds up to
        SYNC_MAX_TRANSFER_BYTES in memory, so use `gregale sandbox session
        sync` for bigger ones and the git fast path.
        """
        return sync_workspace(self._conn, local_dir, to=to, direction=direction, on_conflict=on_conflict, dry_run=dry_run, allow_deletes=allow_deletes, merge=merge, state_dir=state_dir, only=only)

    def transfer_to(
        self,
        target: "Sandbox",
        *,
        dir: Optional[str] = None,
        to_dir: Optional[str] = None,
        on_conflict: str = "fail",
        only: Optional[Sequence[Union[str, SyncSelected]]] = None,
        allow_deletes: bool = False,
        merge: bool = True,
        dry_run: bool = False,
    ) -> TransferResult:
        """Gregale only: brings this sandbox's file changes into target, such as
        a fork's work back into the sandbox it was forked from
        (ADR-20261218140941).

        Only files of dir (default /workspace) that changed here since the two
        last had the same files are written or deleted, in to_dir (default
        dir). A path changed in both is a conflict: on_conflict fail (default)
        reports it in the result and changes nothing, from takes this
        sandbox's, to keeps the target's; what merges is merged first unless
        merge is False. only, allow_deletes, merge and
        dry_run are as sync has them.
        """
        # An AsyncSandbox holds the synchronous one that has the connection.
        other = getattr(target, "_sync", target)
        return transfer(
            self._conn, other._conn, dir=dir, to_dir=to_dir, on_conflict=on_conflict, only=only,
            allow_deletes=allow_deletes, merge=merge, dry_run=dry_run,
        )

    def run_synced(self, local_dir: str, cmd: Union[str, List[str]], **options: Any) -> RunSyncedResult:
        """Gregale only: syncs local_dir, runs cmd in the synced directory as
        commands.run does, and syncs again to bring back the files it changed.

        options are sync's (but for direction and dry_run) and cwd, envs,
        user, timeout, on_stdout and on_stderr. Nothing runs when the first
        sync is not applied. A non-zero exit is returned in command, not
        raised.
        """
        return run_synced(self._conn, self.commands, local_dir, cmd, **options)

    def sync_watch(
        self,
        local_dir: str,
        *,
        poll: float = 2.0,
        on_sync: Optional[Callable[[SyncResult], Any]] = None,
        on_error: Optional[Callable[[Exception], Any]] = None,
        **options: Any,
    ) -> SyncWatch:
        """Gregale only: syncs local_dir as sync does (options are sync's, but
        for dry_run), then again whenever either side changes, on a background
        thread, until stop() or the session ends.

        on_sync gets the result of each sync that changed something or
        stopped on conflicts or held deletes; a stopped one is tried again at
        the next change. on_error gets the error of one that failed; it is
        tried again after 15 s unless the session has ended. poll is how
        often, in seconds, the local directory is checked; a large tree is
        checked less often. Watching does not keep the session awake; a
        local change resumes a paused one.
        """
        return watch_workspace(self._conn, local_dir, poll=poll, on_sync=on_sync, on_error=on_error, **options)

    def get_host(self, port: int) -> str:
        """The preview host of an exposed port.

        Gregale exposes ports with an API call, so a port must be exposed
        first: pass ports= at create, or call expose_port(port).
        """
        view = self._ports.get(port)
        if view is None:
            raise UnsupportedException(
                f"get_host({port}) before the port is exposed",
                f"call sandbox.expose_port({port}), or pass ports=[{port}] to Sandbox.create",
            )
        return urlsplit(view["url"]).netloc

    def preview_token(self, port: int) -> Optional[str]:
        """The preview token a private port's requests need (bearer or ?gregale_preview_token=)."""
        view = self._ports.get(port)
        return view.get("preview_token") if view else None

    def download_url(self, path: str, user: Optional[str] = None, use_signature_expiration: Optional[int] = None) -> str:
        """A short-lived URL that downloads one file in /workspace with no API
        key or session token. user is E2B's and ignored: a Gregale session
        has one user. use_signature_expiration is the URL's lifetime in
        seconds (default 900, at most 86400); it stops working when the
        session ends. The parameters are in E2B's order."""
        del user
        return self._file_link("download_url", path, "read", use_signature_expiration)

    def upload_url(self, path: Optional[str] = None, user: Optional[str] = None, use_signature_expiration: Optional[int] = None) -> str:
        """A short-lived URL that writes one file in /workspace: PUT the
        bytes, or POST them raw or as a multipart form's file. Parent
        directories are created. user is E2B's and ignored. A link names one
        file, so path is required here although E2B's is optional."""
        del user
        if path is None:
            raise UnsupportedException("upload_url()", "a Gregale upload link names one file; pass its path")
        return self._file_link("upload_url", path, "write", use_signature_expiration)

    def _file_link(self, call: str, path: str, op: str, expires_in_s: Optional[int]) -> str:
        rel = workspace_relative(path)
        if rel is None or rel == ".":
            raise UnsupportedException(f"{call}({path})", f"links reach one file inside {WORKSPACE}; copy the file there first")
        link = self._conn.control("POST", "/file-links", json_body={"path": rel, "op": op, "expires_in_s": expires_in_s})
        # apid answers an absolute path; it goes under the API base as data
        # calls do, so a base with a path prefix (a proxy) keeps it.
        url = link["url"]
        return self._conn.api.api_base.rstrip("/") + url if url.startswith("/") else url

    def _load_ports(self) -> None:
        """Learns the ports an existing session already exposes."""
        for p in self._list_ports():
            self._ports[int(p["port"])] = p

    def _list_ports(self) -> List[Dict[str, Any]]:
        try:
            return list(self._conn.control("GET", "/ports").get("items", []))
        except Exception:  # noqa: BLE001 - previews may be off on this installation
            return []

    def browser(self, timeout: float = 30) -> "BrowserEndpoint":
        """Starts the sandbox's headless Chromium, if it is not running, and
        exposes its DevTools protocol privately (a Gregale extension; E2B has
        no browser call, ADR-20261201180101 §1).

        Connect with playwright-python:
        ``p.chromium.connect_over_cdp(b.cdp_url, headers=b.headers)``. Pages
        reach the web only in a session created with network="web"; files the
        browser downloads land in /workspace/downloads. Each call mints a
        fresh preview token. Create the session with browser=True (and at
        least 1024 MB of RAM) to boot with the browser already running.
        """
        wait = max(1, min(math.ceil(timeout), BROWSER_START_MAX_S))
        try:
            self.commands.run(f"{BROWSER_CMD} --wait 1", timeout=15)
        except CommandExitException:
            # It runs until Chromium exits, so it goes in the background.
            self.commands.run(BROWSER_CMD, background=True)
            try:
                self.commands.run(f"{BROWSER_CMD} --wait {wait}", timeout=wait + 15)
            except CommandExitException as err:
                raise SandboxException(f"the sandbox browser did not start within {wait} s: {(err.stdout + err.stderr).strip()}") from err
        view = self._conn.control("POST", "/ports", json_body={"port": BROWSER_CDP_PORT, "visibility": "private"})
        self._ports[BROWSER_CDP_PORT] = view
        token = view.get("preview_token")
        return BrowserEndpoint(
            cdp_url=view["url"],
            headers={"Authorization": f"Bearer {token}"} if token else {},
            token_expires_at=view.get("preview_token_expires_at"),
        )

    def get_metrics(self, start: Optional[datetime] = None, end: Optional[datetime] = None) -> List[SandboxMetrics]:
        """The session's samples of the last hour, one per 5 s, oldest first,
        within start and end when given (timezone-aware). A session that is
        not running has none. Reading them never resumes, thaws or keeps the
        session awake."""
        view = self._conn.read()
        if view.get("state") not in ("ready", "frozen"):
            return []
        try:
            stats = self._conn.json("GET", "/stats")
        except UnsupportedException:
            return []  # a node without live stats
        except SandboxException as err:
            # Paused or moved since the read.
            if getattr(err.__cause__, "code", "") == "sandbox_not_ready":
                return []
            raise
        return _metrics_from(stats, start, end)

    def get_mcp_url(self) -> str:
        """The address of the sandbox's MCP gateway, for a sandbox created
        with ``mcp``. Unlike E2B's it answers inside the sandbox only and needs
        no token: give it to the agent that runs there."""
        url = (self._conn.read().get("mcp") or {}).get("url")
        if not url:
            raise UnsupportedException("get_mcp_url", 'this sandbox has no MCP servers; create it with mcp={"servers": [...]}')
        return str(url)

    # A browser session's network and console capture (ADR-20261206083500), a
    # Gregale extension. Each read is a browser action, so it needs a session
    # created with browser=True; it counts against the session's capture
    # reads, not its action cap.

    def browser_network(
        self, *, limit: Optional[int] = None, after: int = 0, url_contains: Optional[str] = None, errors_only: bool = False
    ) -> Dict[str, Any]:
        """The browser's recent requests in the order they last changed:
        {entries, next_after, dropped, pending}. Secret header and URL
        parameter values read [redacted]; page on with after=next_after. A
        request listed while pending is listed again once it ends, so keep
        entries by seq."""
        return self._browser_capture(
            {"kind": "network", "limit": limit, "after": after or None, "url_contains": url_contains or None, "errors_only": errors_only or None}
        )

    def browser_console(self, *, limit: Optional[int] = None, after: int = 0, level: Optional[str] = None) -> Dict[str, Any]:
        """The browser's recent console messages, uncaught exceptions and log
        entries, oldest first: {entries, next_after, dropped}. level is all,
        warning or error."""
        return self._browser_capture({"kind": "console", "limit": limit, "after": after or None, "level": level})

    def browser_network_body(self, entry: int) -> Dict[str, Any]:
        """One request's response body, at most 128 KiB: {entry, mime_type,
        encoding, body, truncated}; encoding base64 for binary bodies. Needs
        a session created with capture_bodies=True."""
        return self._browser_capture({"kind": "network_body", "entry": entry})

    def browser_har(self, path: Optional[str] = None) -> Dict[str, Any]:
        """Writes the browser's captured requests as a HAR 1.2 file under
        /workspace and returns {path, entries, bytes}; read it with
        files.read."""
        return self._browser_capture({"kind": "har", "path": path})

    def browser_answer_dialog(self, accept: bool, text: Optional[str] = None) -> Dict[str, Any]:
        """Answers the JavaScript dialog open on the browser's active tab
        (ADR-20261206152828 §3): OK with accept=True, and text for a prompt.
        Returns the snapshot action's result; its dialogs list the dialog it
        answered, empty when none was open. Needs browser=True; a session
        answers dialogs itself unless created with dialogs="leave"."""
        if text is not None and not accept:
            raise InvalidArgumentException("text goes with accept=True")
        dialog: Dict[str, Any] = {"accept": bool(accept)}
        if text:
            dialog["text"] = text
        return self._browser_capture({"kind": "snapshot", "dialog": dialog})

    # Logins in and out as Playwright storageState (ADR-20261206194509): the
    # file passes through a temporary /workspace file; Gregale keeps no copy.

    def browser_load_storage_state(self, state: Union[Dict[str, Any], str, bytes]) -> Dict[str, Any]:
        """Loads logins into the browser: a Playwright storageState as a
        dict or its JSON text. Cookies and localStorage are applied on top
        of the browser's own. Returns {cookies, origins, skipped}; expired
        or malformed cookies are skipped. Needs browser=True."""
        data = state if isinstance(state, bytes) else state.encode() if isinstance(state, str) else json.dumps(state).encode()
        if len(data) > STORAGE_STATE_MAX_BYTES:
            raise InvalidArgumentException(f"the storage state is {len(data)} bytes, over 4 MiB")
        path = _storage_state_temp()
        self.files.write(path, data)
        try:
            return self._browser_capture({"kind": "storage_state_import", "storage_state": {"path": path, "remove": True}})
        except BaseException:
            # A refused or failed action may not have read (and removed) it.
            _remove_quietly(self.files, path)
            raise

    def browser_storage_state(self) -> Dict[str, Any]:
        """The browser's logins as a Playwright storageState dict: its
        cookies and the localStorage of the origins it has visited. Pass it
        to playwright's new_context(storage_state=...) or another session's
        browser_load_storage_state. It holds session cookies: keep it like a
        password. Needs browser=True."""
        path = _storage_state_temp()
        try:
            self._browser_capture({"kind": "storage_state_export", "storage_state": {"path": path}})
            data = self.files.read(path, format="bytes")
            if len(data) > STORAGE_STATE_MAX_BYTES:
                raise SandboxException(f"the storage state is {len(data)} bytes, over 4 MiB")
            return dict(json.loads(data))
        finally:
            _remove_quietly(self.files, path)

    # PDFs and full-page screenshots (ADR-20261208072512).

    def browser_pdf(
        self,
        path: Optional[str] = None,
        *,
        format: Optional[str] = None,  # noqa: A002 - Playwright's name
        width: Optional[str] = None,
        height: Optional[str] = None,
        landscape: bool = False,
        scale: Optional[float] = None,
        print_background: bool = False,
        page_ranges: Optional[str] = None,
        margin: Optional[Dict[str, str]] = None,
        display_header_footer: bool = False,
        header_template: Optional[str] = None,
        footer_template: Optional[str] = None,
        prefer_css_page_size: bool = False,
        outline: bool = False,
        tagged: bool = False,
    ) -> Dict[str, Any]:
        """Prints the browser's active tab to a PDF with Playwright's
        page.pdf() options (format Letter..A6, or width and height as CSS
        lengths such as "8.5in"; margin {top, right, bottom, left}). The file
        is written under /workspace (/workspace/page.pdf by default), and
        Gregale keeps a copy for a day after the session ends. Returns
        {path, bytes, pdf_url, data}; data is the kept copy. Needs
        browser=True."""
        options = {
            "path": path,
            "format": format,
            "width": width,
            "height": height,
            "landscape": landscape or None,
            "scale": scale,
            "print_background": print_background or None,
            "page_ranges": page_ranges,
            "margin": margin,
            "display_header_footer": display_header_footer or None,
            "header_template": header_template,
            "footer_template": footer_template,
            "prefer_css_page_size": prefer_css_page_size or None,
            "outline": outline or None,
            "tagged": tagged or None,
        }
        res = self._browser_action({"kind": "pdf", "pdf": {k: v for k, v in options.items() if v is not None}})
        written = dict(res.get("result") or {})
        if not res.get("pdf_url"):
            raise SandboxException(f"the PDF was written to {written.get('path')} but Gregale could not keep a copy; read it with files.read")
        data = self._conn.control_bytes("GET", f"/actions/{res['seq']}/pdf")
        return {"path": written.get("path"), "bytes": written.get("bytes"), "pdf_url": res["pdf_url"], "data": data}

    def browser_screenshot(self, *, full_page: bool = False) -> bytes:
        """A JPEG of the browser's viewport, or with full_page=True of the
        whole page (each side at most 16384 px; a page whose image is over
        1 MiB is refused). Needs browser=True."""
        res = self._browser_action({"kind": "snapshot", "screenshot": True, "full_page": full_page or None})
        if not res.get("screenshot_url"):
            if (res.get("result") or {}).get("screenshot_withheld"):
                raise SandboxException("card details on the page could not be covered; try again once the page has settled")
            too_large = (res.get("result") or {}).get("screenshot_too_large")
            raise SandboxException("the page's image is over 1 MiB; take the viewport instead" if too_large else "the screenshot was not kept")
        return self._conn.control_bytes("GET", f"/actions/{res['seq']}/screenshot")

    def browser_act(self, kind: str, **fields: Any) -> Dict[str, Any]:
        """Runs one browser action to its end and returns it: {seq, kind,
        result (the page snapshot), screenshot_url, ...}; a failed action
        raises with its output. fields are the actions API's, in snake case:
        url, ref, text, submit, key, direction, values, wait_for, wait_ms,
        paths, tab, max_chars, screenshot, full_page, dialog, and the form
        and page action fields (ADR-20261211201414): selector (a CSS selector
        in place of ref), button and click_count (click), to_ref or
        to_selector (drag) and checked (check), and request_help's reason,
        which asks you to help in the live view, and type_secret's name, the
        typed credential to type into ref or selector. For example
        browser_act("click", selector="#row", click_count=2),
        browser_act("drag", ref=3, to_selector="#done"),
        browser_act("check", selector="#terms", checked=True) or
        browser_act("wait", wait_for="network_idle"). Needs browser=True."""
        return self._browser_action({"kind": kind, **{k: v for k, v in fields.items() if v is not None}})

    # Structured extraction (ADR-20261210083758).

    def browser_extract(
        self,
        schema: Dict[str, Any],
        *,
        integration_id: str,
        model: str,
        instruction: Optional[str] = None,
        selector: Optional[str] = None,
    ) -> Dict[str, Any]:
        """Has a model read the browser's page, or the elements a CSS
        selector matches, and answer JSON matching schema (its top level an
        object), through one of the account's AI gateway integrations; its
        provider bills that integration's account. Returns {data, url,
        title, page_truncated, integration_id, model, ai_request_id, usage}.
        data is page content a model read: it can be wrong. A failed
        extraction raises with its code, such as
        sandbox_extract_invalid_output. Needs browser=True."""
        extract = {"integration_id": integration_id, "model": model, "schema": schema, "instruction": instruction, "selector": selector}
        try:
            res = self._browser_action({"kind": "extract", "extract": {k: v for k, v in extract.items() if v is not None}})
        except SandboxException as err:
            try:
                failed = json.loads(str(err))
            except ValueError:
                raise
            if not isinstance(failed, dict) or not failed.get("code"):
                raise
            raise SandboxException(f"{failed.get('detail') or 'browser extract failed'} ({failed['code']})") from None
        return dict(res.get("result") or {})

    def _browser_capture(self, body: Dict[str, Any]) -> Dict[str, Any]:
        return dict(self._browser_action(body).get("result") or {})

    def _browser_action(self, body: Dict[str, Any]) -> Dict[str, Any]:
        """Runs a browser action to its end and returns it; one that did
        not exit 0 raises."""
        accepted = self._conn.control("POST", "/actions", json_body=body)
        seq = accepted["seq"]
        while True:
            res = self._conn.control("GET", f"/actions/{seq}", query={"wait": BROWSER_ACTION_POLL_S})
            if res.get("state") == "done":
                break
        if res.get("exit_code") != 0:
            raise SandboxException((res.get("output") or "").strip() or f"browser {body['kind']} failed")
        return dict(res)

    def create_checkpoint(self, name: str, metadata: Optional[Dict[str, str]] = None, poll: float = 2.0) -> "CheckpointInfo":
        """Gregale only: captures this session's memory and disk once as a
        named checkpoint and waits until it is ready. Start sessions from it
        with Sandbox.create(checkpoint=name); it lives until deleted."""
        self._conn.control("POST", "/checkpoints", json_body={"name": name, "labels": metadata})
        while True:
            try:
                k = self._conn.api.control("GET", f"/v1/sandbox-checkpoints/{quote(name, safe='')}")
            except ApiError as err:
                raise to_sandbox_error(err, "Sandbox.create_checkpoint") from err
            if k.get("state") == "ready":
                return CheckpointInfo(id=k["id"], name=k["name"], state="ready")
            if k.get("state") == "failed":
                e = k.get("error") or {}
                raise SandboxException(f"checkpoint {name} failed: {e.get('code', 'unknown')}: {e.get('message', '')}")
            time.sleep(poll)

    @staticmethod
    def list_checkpoints(**opts: Any) -> List["CheckpointInfo"]:
        """Gregale only: this account's checkpoints, newest first."""
        res = volume_module.control(opts, "checkpoints", "GET", "/v1/sandbox-checkpoints")
        return [_checkpoint(k) for k in res.get("items") or []]

    @staticmethod
    def get_checkpoint(name: str, **opts: Any) -> "CheckpointInfo":
        """Gregale only: one checkpoint by name or ID."""
        return _checkpoint(volume_module.control(opts, f"checkpoint {name}", "GET", f"/v1/sandbox-checkpoints/{quote(name, safe='')}"))

    @staticmethod
    def delete_checkpoint(name: str, **opts: Any) -> bool:
        """Gregale only: deletes a checkpoint and its stored memory and disk;
        False when there is none. Sessions started from it keep running."""
        return volume_module.delete_resource(opts, f"/v1/sandbox-checkpoints/{quote(name, safe='')}", f"checkpoint {name}")

    def create_snapshot(self, *, workspace_only: bool = False) -> "SnapshotInfo":
        """Saves the whole sandbox: its memory, processes, packages and
        files. Sandbox.create(snapshot_id) starts any number of sessions
        from it, and it is kept until delete_snapshot. It is a checkpoint
        under a generated name, so it counts toward the plan's checkpoints.

        Gregale only: workspace_only=True saves the files in /workspace
        alone; that snapshot expires with the plan's snapshot retention.
        """
        if workspace_only:
            res = self._conn.json("POST", "/workspace:persist", json_body={})
            return SnapshotInfo(snapshot_id=res["snapshot_id"])
        name = f"snapshot-{secrets.token_hex(12)}"
        try:
            self.create_checkpoint(name)
        except UnsupportedException as err:
            raise UnsupportedException(
                "create_snapshot", f"{err.__cause__ or err}. create_snapshot(workspace_only=True) saves the files in /workspace"
            ) from err
        except BaseException:
            # Half a snapshot has no id anyone holds, and it counts toward the plan.
            with contextlib.suppress(Exception):
                self._conn.api.control("DELETE", f"/v1/sandbox-checkpoints/{name}")
            raise
        return SnapshotInfo(snapshot_id=name)

    def _list_own_snapshots(self, **opts: Any) -> "SnapshotPaginator":
        return SnapshotPaginator(self._conn.api, self.sandbox_id)

    @classmethod
    def _list_snapshots(cls, sandbox_id: Optional[str] = None, *, limit: Optional[int] = None, **opts: Any) -> "SnapshotPaginator":
        return SnapshotPaginator(_ApiOpts(**opts).api(), sandbox_id)

    #: create_snapshot's snapshots, newest first: the account's on the class
    #: (sandbox_id narrows it), this session's on an instance. They come as
    #: one page.
    list_snapshots = _ClassOrInstance(
        lambda self, **opts: self._list_own_snapshots(**opts), lambda cls, *a, **opts: cls._list_snapshots(*a, **opts)
    )

    @staticmethod
    def delete_snapshot(snapshot_id: str, **opts: Any) -> bool:
        """Deletes a snapshot create_snapshot made; False when there is none.
        Sessions started from it keep running."""
        if not _SNAPSHOT.match(snapshot_id):
            raise InvalidArgumentException(f'"{snapshot_id}" is not a create_snapshot id; a workspace or folder snapshot expires on its own')
        return Sandbox.delete_checkpoint(snapshot_id, **opts)

    def snapshot_folder(self, path: str) -> "SnapshotInfo":
        """Gregale only: saves one folder of /workspace, such as
        node_modules. mount_folder and create(folders=...) take its
        snapshot_id; it is kept for the plan's snapshot retention."""
        if not path:
            raise InvalidArgumentException("path is required")
        res = self._conn.json("POST", "/workspace:persist", json_body={"path": path})
        return SnapshotInfo(snapshot_id=res["snapshot_id"])

    def mount_folder(self, snapshot_id: str, path: str) -> str:
        """Gregale only: unpacks a saved folder at path, a new or empty
        directory inside /workspace, and returns its absolute path. This
        session gets its own writable copy: its changes never reach the
        snapshot or another session."""
        body = {"snapshot_id": snapshot_id, "path": path}
        return self._conn.control("POST", "/folders", json_body=body, timeout=FOLDER_MOUNT_TIMEOUT)["path"]


# A mount copies the files into the session within 90 s, or fails.
FOLDER_MOUNT_TIMEOUT = 100.0

# The largest storage state a session imports or exports (pkg/api's
# SandboxBrowserStorageStateMaxBytes).
STORAGE_STATE_MAX_BYTES = 4 << 20


def _storage_state_temp() -> str:
    """A fresh temporary workspace path for a storage state file."""
    return f"{WORKSPACE}/.gregale-storage-state-{secrets.token_hex(8)}.json"


def _remove_quietly(files: Filesystem, path: str) -> None:
    try:
        files.remove(path)
    except Exception:  # noqa: BLE001 - best effort; the session's end removes it anyway
        pass


@dataclass
class BrowserEndpoint:
    """Where the sandbox browser's DevTools protocol answers: cdp_url with
    headers (the preview token) until token_expires_at."""

    cdp_url: str
    headers: Dict[str, str]
    token_expires_at: Optional[str] = None


@dataclass
class VolumeAttach:
    """A named volume attached at create (ADR-20261209094558 §2). mode "rw"
    takes the volume's one writer; "ro" reads a stored version, the newest
    unless version names one."""

    volume: str
    mount_path: str
    mode: str = "rw"
    version: Optional[str] = None


@dataclass
class CheckpointInfo:
    id: str
    name: str
    state: str
    source_sandbox_id: Optional[str] = None
    stored_bytes: Optional[int] = None
    labels: Optional[Dict[str, str]] = None
    shape: Optional[Dict[str, Any]] = None
    created_at: Optional[str] = None
    ready_at: Optional[str] = None


def _checkpoint(k: Dict[str, Any]) -> CheckpointInfo:
    return CheckpointInfo(
        id=k["id"], name=k["name"], state=k["state"], source_sandbox_id=k.get("source_sandbox_id"),
        stored_bytes=k.get("stored_bytes"), labels=k.get("labels"), shape=k.get("shape"),
        created_at=k.get("created_at"), ready_at=k.get("ready_at"),
    )


@dataclass
class SnapshotInfo:
    snapshot_id: str
    extra: Dict[str, Any] = field(default_factory=dict)


class SnapshotPaginator:
    """The snapshots create_snapshot made, newest first, as one page."""

    def __init__(self, api: Api, sandbox_id: Optional[str] = None) -> None:
        self._api = api
        self._sandbox_id = sandbox_id
        self._done = False

    @property
    def has_next(self) -> bool:
        return not self._done

    def next_items(self) -> List[SnapshotInfo]:
        if self._done:
            return []
        try:
            res = self._api.control("GET", "/v1/sandbox-checkpoints")
        except ApiError as err:
            raise to_sandbox_error(err, "Sandbox.list_snapshots") from err
        self._done = True
        return [
            SnapshotInfo(snapshot_id=k["name"])
            for k in res.get("items") or []
            if _SNAPSHOT.match(k["name"]) and k["state"] == "ready" and self._sandbox_id in (None, k.get("source_sandbox_id"))
        ]


#: 100 years of 365 days, the longest paused retention: E2B's "until you kill it".
PAUSED_RETENTION_MAX = 100 * 365 * 86_400


def _paused_retention(field: str, seconds: Any) -> int:
    """A paused retention in whole seconds; the API checks its range."""
    # bool is an int; True would pass as one second. 0 is the API's "the
    # plan's retention", which E2B has no word for.
    if not isinstance(seconds, int) or isinstance(seconds, bool) or seconds <= 0:
        raise InvalidArgumentException(f"{field} must be a positive whole number of seconds; got {seconds!r}")
    return seconds


def _lifecycle_retention(lifecycle: Optional[Dict[str, Any]]) -> Optional[int]:
    """The create request's paused_retention_s for E2B's lifecycle option,
    of which Gregale takes paused_retention alone."""
    if not lifecycle:
        return None
    other = sorted(k for k in lifecycle if k != "paused_retention")
    if other:
        raise InvalidArgumentException(
            f"lifecycle takes paused_retention only; got {', '.join(other)}: create the session with kind=\"persistent\" to have it pause when idle"
        )
    # None is E2B's "until you kill it", as in set_paused_retention.
    seconds = lifecycle["paused_retention"]
    return PAUSED_RETENTION_MAX if seconds is None else _paused_retention('lifecycle["paused_retention"]', seconds)


#: The ids create_snapshot answers: a checkpoint's generated name.
_SNAPSHOT = re.compile(r"^snapshot-[0-9a-f]{24}$")


def _snapshot_checkpoint(template: Optional[str], snapshot_id: Optional[str], checkpoint: Optional[str]) -> Optional[str]:
    """The checkpoint a create starts from: one named, or a snapshot of the
    whole sandbox given as E2B does (as the template) or as snapshot_id."""
    for ref in (template, snapshot_id):
        if ref and _SNAPSHOT.match(ref):
            return ref
    return checkpoint


def _create_body(
    template: Optional[str],
    *,
    timeout: Optional[float] = None,
    metadata: Optional[Dict[str, str]] = None,
    allow_internet_access: Optional[bool] = None,
    image: Optional[str] = None,
    network: Optional[str] = None,
    allow: Optional[List[str]] = None,
    deny: Optional[List[str]] = None,
    egress_proxy: Optional[str] = None,
    credentials: Optional[List[Dict[str, Any]]] = None,
    ram_mb: Optional[int] = None,
    lifetime: Optional[float] = None,
    snapshot_id: Optional[str] = None,
    kind: Optional[str] = None,
    volume_gb: Optional[int] = None,
    vcpu: Optional[int] = None,
    lifecycle: Optional[Dict[str, Any]] = None,
    resolution: Optional[Tuple[int, int]] = None,
    checkpoint: Optional[str] = None,
    volumes: Optional[List[VolumeAttach]] = None,
    locale: Optional[str] = None,
    timezone: Optional[str] = None,
    geolocation: Optional[Tuple[float, ...]] = None,
    device: Optional[str] = None,
    viewport: Optional[Tuple[float, ...]] = None,
    mobile: bool = False,
    user_agent: Optional[str] = None,
) -> Dict[str, Any]:
    """The create request for these options, as POST /v1/sandboxes takes it."""
    name = template or "base"
    # A name that is not a preset is one of the account's templates.
    source: Dict[str, Any]
    checkpoint = _snapshot_checkpoint(template, snapshot_id, checkpoint)
    if checkpoint == snapshot_id:
        snapshot_id = None
    if checkpoint:
        # A checkpoint fixes the session's shape, so no template goes with it.
        source = {"checkpoint": checkpoint}
    elif image:
        if template:
            raise InvalidArgumentException("give a template or an image, not both")
        source = {"image": image}
    else:
        source = {"preset": name} if name in PRESETS else {"preset": "codex"} if name in DEFAULT_TEMPLATES else {"template": name}
    if network is None and allow_internet_access is not None:
        network = "web" if allow_internet_access else "none"
    if egress_proxy:
        # A customer egress proxy is for web sessions (ADR-20261202083459 §1).
        if network not in (None, "web"):
            raise InvalidArgumentException("egress_proxy needs network='web'")
        network = "web"
    if credentials:
        # Brokered credentials (ADR-20261208174206): the gateway swaps a
        # placeholder for the value, so it must see the session's traffic.
        if network == "none":
            raise InvalidArgumentException("credentials need network='web' or 'registries'")
        network = network or "web"
    if allow or deny:
        if network not in (None, "web"):
            raise InvalidArgumentException("allow and deny need network='web'")
        network = "web"
    net: Optional[Dict[str, Any]] = None
    if network:
        rules = {"egress_proxy": egress_proxy, "allow": list(allow or []), "deny": list(deny or [])}
        net = {"mode": network, **{k: v for k, v in rules.items() if v}}
    return {
        **source,
        "ram_mb": ram_mb,
        "network": net,
        "idle_timeout_s": math.ceil(timeout) if timeout else None,
        "lifetime_s": math.ceil(lifetime) if lifetime else None,
        "labels": metadata,
        "snapshot_id": snapshot_id,
        "kind": kind,
        "volume_gb": volume_gb,
        "vcpu": vcpu,
        "paused_retention_s": _lifecycle_retention(lifecycle),
        "resolution": f"{resolution[0]}x{resolution[1]}" if resolution else None,
        "locale": locale or None,
        "timezone": timezone or None,
        "geolocation": _geolocation(geolocation),
        "device": device or None,
        "viewport": _viewport(viewport, mobile),
        "user_agent": user_agent or None,
        "volumes": [
            {"volume": v.volume, "mount_path": v.mount_path, "mode": v.mode, **({"version": v.version} if v.version else {})}
            for v in volumes
        ]
        if volumes
        else None,
        "credentials": list(credentials) if credentials else None,
    }


def _viewport(vp: Optional[Tuple[float, ...]], mobile: bool) -> Optional[Dict[str, Any]]:
    """The create request's viewport for (width, height[, scale]) and mobile
    (ADR-20261205144118 §1); apid checks the ranges."""
    if vp is None:
        if mobile:
            raise InvalidArgumentException("mobile goes with viewport; a device knows whether it is mobile")
        return None
    if len(vp) not in (2, 3):
        raise InvalidArgumentException("viewport is (width, height) or (width, height, scale)")
    if any(float(v) != int(v) for v in vp[:2]):
        raise InvalidArgumentException("viewport width and height are whole CSS pixels")
    out: Dict[str, Any] = {"width": int(vp[0]), "height": int(vp[1])}
    if len(vp) == 3:
        out["scale"] = float(vp[2])
    if mobile:
        out["mobile"] = True
    return out


def _geolocation(geo: Optional[Tuple[float, ...]]) -> Optional[Dict[str, Any]]:
    """The create request's geolocation for (latitude, longitude[, accuracy
    metres]) (ADR-20261204171327 §1); apid checks the ranges."""
    if geo is None:
        return None
    if len(geo) not in (2, 3):
        raise InvalidArgumentException("geolocation is (latitude, longitude) or (latitude, longitude, accuracy_m)")
    out: Dict[str, Any] = {"latitude": float(geo[0]), "longitude": float(geo[1])}
    if len(geo) == 3:
        out["accuracy"] = int(geo[2])
    return out


def _kill_quietly(sandboxes: List["Sandbox"]) -> None:
    """Closes sessions after a failed start; the first error is the one raised."""
    for sandbox in sandboxes:
        try:
            sandbox.kill()
        except Exception:  # noqa: BLE001 - the first error is the one to raise
            pass
