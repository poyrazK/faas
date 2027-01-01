"""Gregale only: named sandbox volumes and checkpoint management
(ADR-20261209094558).

A named volume is storage sessions share: one writer at a time, any number
of readers of a stored version, kept until deleted. Attach one with
``Sandbox.create(volumes=[VolumeAttach(...)])``.

Both are behind per-account flags and apid switches: while they are off for
an account, calls raise UnsupportedException (or NotFoundException for a
route the account cannot see).
"""

from __future__ import annotations

import builtins
import time
from typing import Any, Callable, Dict, List, Optional, Union
from urllib.parse import quote

from .api import Api, ApiError, Transport, to_sandbox_error
from .errors import SandboxException, TimeoutException

# Refusals that mean "there is no such resource"; a route hidden by the
# account's flag is also a 404, with another code.
_NOT_FOUND = ("sandbox_checkpoint_not_found", "sandbox_volume_not_found")


def _api(
    api_key: Optional[str] = None,
    api_base: Optional[str] = None,
    request_timeout: Optional[float] = None,
    transport: Optional[Transport] = None,
) -> Api:
    return Api(api_key, api_base, request_timeout, transport)


def control(opts: Dict[str, Any], what: str, method: str, path: str, json_body: Any = None, **args: Any) -> Any:
    """One control-plane call, its refusal raised as an E2B-style exception."""
    try:
        if json_body is None:
            return _api(**opts).control(method, path, **args)
        return _api(**opts).control(method, path, json_body=json_body, **args)
    except ApiError as err:
        raise to_sandbox_error(err, what) from err


def delete_resource(opts: Dict[str, Any], path: str, what: str) -> bool:
    """Deletes a resource; False when there is none."""
    try:
        _api(**opts).control("DELETE", path)
        return True
    except ApiError as err:
        if err.code in _NOT_FOUND:
            return False
        raise to_sandbox_error(err, what) from err


def _path(name: str) -> str:
    return f"/v1/sandbox-volumes/{quote(name, safe='')}"


def _poll(what: str, first: Dict[str, Any], done: Callable[[Dict[str, Any]], bool], read: Callable[[], Dict[str, Any]], timeout: float) -> Dict[str, Any]:
    """Reads until done answers True, a little less often each time."""
    v, delay, deadline = first, 0.25, time.monotonic() + timeout
    while not done(v):
        if time.monotonic() >= deadline:
            raise TimeoutException(f"{what} has not taken the change yet; read it again later")
        time.sleep(delay)
        delay = min(delay * 2, 2.0)
        v = read()
    return v


def _change(opts: Dict[str, Any], name: str, method: str, route: str, wait: bool, wait_timeout: float, **args: Any) -> Dict[str, Any]:
    """Asks for a change to a volume's files and waits until it is made."""
    what = f"volume {name}"
    first = control(opts, what, method, f"{_path(name)}/{route}", **args)
    if not wait:
        return first
    upload = f"{_path(name)}/uploads/{quote(first['id'], safe='')}"
    out = _poll(what, first, lambda c: c["state"] != "pending", lambda: control(opts, what, "GET", upload), wait_timeout)
    if out["state"] == "failed":
        raise SandboxException(f"{what}: {out['path']}: {out.get('error') or 'the change failed'}")
    return out


class Volume:
    """Named sandbox volumes. Every method takes the volume's name or ID and
    the connection options (api_key, api_base, request_timeout, transport);
    each answers the API's JSON as a dict."""

    @staticmethod
    def create(
        name: str,
        size_gb: Optional[int] = None,
        metadata: Optional[Dict[str, str]] = None,
        from_version: Optional[str] = None,
        **opts: Any,
    ) -> Dict[str, Any]:
        body: Dict[str, Any] = {"name": name}
        if size_gb:
            body["size_gb"] = size_gb
        if metadata:
            body["labels"] = metadata
        if from_version:
            body["from_version"] = from_version
        return control(opts, f"volume {name}", "POST", "/v1/sandbox-volumes", body)

    @staticmethod
    def get(name: str, **opts: Any) -> Dict[str, Any]:
        return control(opts, f"volume {name}", "GET", _path(name))

    @staticmethod
    def list(**opts: Any) -> List[Dict[str, Any]]:
        return builtins.list(control(opts, "volumes", "GET", "/v1/sandbox-volumes").get("items") or [])

    @staticmethod
    def list_versions(name: str, **opts: Any) -> List[Dict[str, Any]]:
        """The volume's stored versions, newest first."""
        return builtins.list(control(opts, f"volume {name}", "GET", _path(name) + "/versions").get("items") or [])

    @staticmethod
    def publish(name: str, **opts: Any) -> Dict[str, Any]:
        """Has the writer session store a version now, so readers can start on
        it. While version_requested_at is set the version is being taken."""
        return control(opts, f"volume {name}", "POST", _path(name) + "/versions", {})

    @staticmethod
    def grow(name: str, size_gb: int, **opts: Any) -> Dict[str, Any]:
        """Grows the volume to size_gb; it never shrinks."""
        return control(opts, f"volume {name}", "PATCH", _path(name), {"size_gb": size_gb})

    @staticmethod
    def rollback(name: str, version: str, wait: bool = True, wait_timeout: float = 300, **opts: Any) -> Dict[str, Any]:
        """Makes a volume no session writes one of its stored versions again,
        and waits until it is. The state before stays a stored version for a
        day, so rolling back to that undoes it."""
        what = f"volume {name}"
        first = control(opts, what, "POST", _path(name) + "/rollback", {"version": version})
        if not first.get("copy_from_version") or not wait:
            return first
        v = _poll(what, first, lambda x: not x.get("copy_from_version"), lambda: Volume.get(name, **opts), wait_timeout)
        if (v.get("latest_version") or {}).get("id") == (first.get("latest_version") or {}).get("id"):
            raise SandboxException(f"{what}: version {version} could not be read; the volume is unchanged")
        return v

    @staticmethod
    def diff(name: str, from_version: str, to_version: Optional[str] = None, path: Optional[str] = None, **opts: Any) -> Dict[str, Any]:
        """What changed from one stored version to another, or to the newest,
        at and beneath path. An added or removed directory stands for all that
        is in it; truncated says there may be more."""
        return control(opts, f"volume {name}", "GET", _path(name) + "/files:diff", query={"from": from_version, "to": to_version, "path": path})

    @staticmethod
    def list_files(name: str, path: str = "/", version: Optional[str] = None, **opts: Any) -> List[Dict[str, Any]]:
        """One directory of a stored version, the newest unless named, without
        a session."""
        out: List[Dict[str, Any]] = []
        cursor: Optional[str] = None
        while True:
            page = control(opts, f"volume {name}", "GET", _path(name) + "/files:list", query={"path": path, "version": version, "cursor": cursor})
            out.extend(page.get("items") or [])
            # Later pages come from the version the first one did.
            version, cursor = page.get("version"), page.get("next_cursor")
            if not cursor:
                return out

    @staticmethod
    def read_file(name: str, path: str, version: Optional[str] = None, **opts: Any) -> bytes:
        """A file of a stored version, the newest unless named, without a
        session."""
        try:
            return _api(**opts).control_bytes("GET", _path(name) + "/files", query={"path": path, "version": version})
        except ApiError as err:
            raise to_sandbox_error(err, f"volume {name}: {path}") from err

    @staticmethod
    def write_file(
        name: str, path: str, data: Union[str, bytes], mode: Optional[int] = None, wait: bool = True, wait_timeout: float = 300, **opts: Any
    ) -> Dict[str, Any]:
        """Writes a file of up to 64 MiB into a volume no session writes, and
        waits until the volume has it. Missing directories are made."""
        body = data.encode() if isinstance(data, str) else bytes(data)
        query = {"path": path, "mode": None if mode is None else format(mode, "o")}
        return _change(opts, name, "PUT", "files", wait, wait_timeout, query=query, body=body)

    @staticmethod
    def delete_file(name: str, path: str, recursive: bool = False, wait: bool = True, wait_timeout: float = 300, **opts: Any) -> Dict[str, Any]:
        """Deletes a file, symlink or directory; a directory that holds
        something needs recursive."""
        return _change(opts, name, "DELETE", "files", wait, wait_timeout, query={"path": path, "recursive": recursive or None})

    @staticmethod
    def move_file(name: str, from_path: str, to_path: str, wait: bool = True, wait_timeout: float = 300, **opts: Any) -> Dict[str, Any]:
        """Moves a file, or renames a directory within its parent. Nothing may
        be at to_path."""
        return _change(opts, name, "POST", "files:move", wait, wait_timeout, json_body={"from": from_path, "to": to_path})

    @staticmethod
    def make_dir(name: str, path: str, wait: bool = True, wait_timeout: float = 300, **opts: Any) -> Dict[str, Any]:
        """Makes a directory and its missing parents."""
        return _change(opts, name, "POST", "files:mkdir", wait, wait_timeout, json_body={"path": path})

    @staticmethod
    def delete(name: str, **opts: Any) -> bool:
        """Deletes the volume and every stored version; False when there is none."""
        return delete_resource(opts, _path(name), f"volume {name}")
