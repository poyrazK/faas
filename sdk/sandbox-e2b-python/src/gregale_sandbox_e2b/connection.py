"""One session's connection: its token, re-minted from the API key as it
nears expiry, and its data-plane calls."""

from __future__ import annotations

import json
import re
import time
from datetime import datetime
from typing import Any, Dict, Mapping, Optional, Tuple

from .api import Api, ApiError, Response, to_sandbox_error
from .errors import SandboxException, SandboxNotFoundException, TimeoutException, VolumeVersionBehindException

#: The states of a persistent session that has no running VM (ADR-20261122132055).
PAUSED = {"pausing", "paused", "resuming"}
# A paused persistent session is live: it resumes.
LIVE = {"queued", "starting", "ready", "frozen"} | PAUSED
PLACED = {"ready", "frozen"}
# A call's token works in these: a paused session's token names no VM, and
# the data plane resumes the session on the call (ADR-20261122132055).
CALLABLE = PLACED | PAUSED
MARGIN_S = 60.0
#: A data-plane answer whose call resumed the session, or found it moved,
#: carries a fresh token and its expiry (ADR-20261122132055 §1).
TOKEN_HEADER = "X-Gregale-Sandbox-Token"
TOKEN_EXPIRES_HEADER = "X-Gregale-Sandbox-Token-Expires-At"


def _header(headers: Optional[Mapping[str, str]], name: str) -> Optional[str]:
    """A header by name, whatever case the transport keeps it in."""
    if not headers:
        return None
    value = headers.get(name)
    if value is not None:
        return value
    lower = name.lower()
    for key, value in headers.items():
        if key.lower() == lower:
            return value
    return None

_FRACTION = re.compile(r"\.(\d+)")


def parse_time(value: str) -> datetime:
    """An RFC 3339 time as the API writes it (nanoseconds and a Z suffix)."""
    return datetime.fromisoformat(_FRACTION.sub(lambda m: f".{m[1][:6]:0<6}", value).replace("Z", "+00:00"))


class Connection:
    def __init__(self, api: Api, sandbox_id: str, envs: Optional[Dict[str, str]] = None, ready_timeout: float = 120.0) -> None:
        self.api = api
        self.sandbox_id = sandbox_id
        self.envs = dict(envs or {})
        self.ready_timeout = ready_timeout
        #: Set once a resume was asked for, so a refusal ends the wait.
        self.resume_asked = False
        self._token: Optional[Tuple[str, float]] = None

    @property
    def path(self) -> str:
        return f"/v1/sandboxes/{self.sandbox_id}"

    def read(self, **args: Any) -> Dict[str, Any]:
        """Reads the session, keeping the token the read minted."""
        try:
            view = self.api.control("GET", self.path, **args)
        except ApiError as err:
            raise to_sandbox_error(err, f"sandbox {self.sandbox_id}") from err
        token, expires = view.get("token"), view.get("token_expires_at")
        self._token = (token, parse_time(expires).timestamp()) if token and expires else None
        return view

    def wait_ready(self, **args: Any) -> Dict[str, Any]:
        """Waits until the session runs on a node; fails if it has ended."""
        return self._wait_for(PLACED, **args)

    def _wait_for(self, states: Any, **args: Any) -> Dict[str, Any]:
        """Waits until a read mints a token in one of states; fails if the session has ended."""
        deadline = time.monotonic() + self.ready_timeout
        delay = 0.25
        while True:
            view = self.read(**args)
            closing = view.get("close_requested_at")
            if view.get("state") not in LIVE or closing:
                outcome = view.get("outcome") or {}
                code = f" ({outcome['code']})" if outcome.get("code") else ""
                raise SandboxNotFoundException(f"sandbox {self.sandbox_id} is {'closing' if closing else view.get('state')}{code}")
            if view.get("state") in states and self._token:
                return view
            outcome = view.get("outcome") or {}
            if self.resume_asked and view.get("state") == "paused" and not view.get("resume_requested_at") and outcome.get("code"):
                # The resume was refused and the session is back to paused,
                # saying why (ADR-20261209094558 amendment 1).
                why = f"sandbox {self.sandbox_id} did not resume: {outcome['code']}" + (f" ({outcome['message']})" if outcome.get("message") else "")
                if outcome["code"] == "sandbox_volume_version_behind":
                    raise VolumeVersionBehindException(why)
                raise SandboxException(why)
            if time.monotonic() >= deadline:
                raise TimeoutException(f"sandbox {self.sandbox_id} did not start within {self.ready_timeout:g} s")
            time.sleep(delay)
            delay = min(delay * 2, 2.0)

    def token(self) -> str:
        if not self._token or self._token[1] - MARGIN_S <= time.time():
            # Not wait_ready: a paused session would never get there, while
            # its fresh token makes the call resume it.
            self._wait_for(CALLABLE)
        assert self._token is not None
        return self._token[0]

    def call(self, method: str, sub: str, **args: Any) -> Response:
        """A data-plane call. A fresh token an answer carries is kept for the
        next calls; a token the data plane no longer takes is re-minted once,
        unless the refusal itself carried a fresh one (an upload that met the
        session's old VM), which the retry uses."""
        path = self.path + sub
        try:
            try:
                return self._adopt(self.api.data(method, path, self.token(), **args))
            except ApiError as err:
                fresh = self._adopt_headers(err.headers)
                stale = (err.status == 404 and err.code == "") or err.code == "sandbox_not_ready"
                if not stale:
                    raise
                if not fresh:
                    self._token = None
                return self._adopt(self.api.data(method, path, self.token(), **args))
        except ApiError as err:
            raise to_sandbox_error(err, f"{method} {sub}") from err

    def _adopt(self, res: Response) -> Response:
        self._adopt_headers(res.headers)
        return res

    def _adopt_headers(self, headers: Optional[Mapping[str, str]]) -> bool:
        """Keeps a fresh token from an answer's headers; reports whether there was one."""
        token, expires = _header(headers, TOKEN_HEADER), _header(headers, TOKEN_EXPIRES_HEADER)
        if not token or not expires:
            return False
        try:
            self._token = (token, parse_time(expires).timestamp())
        except ValueError:
            return False
        return True

    def json(self, method: str, sub: str, **args: Any) -> Any:
        res = self.call(method, sub, **args)
        try:
            return json.loads(res.read() or b"null")
        finally:
            res.close()

    def control(self, method: str, sub: str, **args: Any) -> Any:
        try:
            return self.api.control(method, self.path + sub, **args)
        except ApiError as err:
            raise to_sandbox_error(err, f"{method} {self.path + sub}") from err

    def control_bytes(self, method: str, sub: str, **args: Any) -> bytes:
        try:
            return self.api.control_bytes(method, self.path + sub, **args)
        except ApiError as err:
            raise to_sandbox_error(err, f"{method} {self.path + sub}") from err
