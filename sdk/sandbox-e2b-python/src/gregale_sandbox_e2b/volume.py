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
from typing import Any, Dict, List, Optional
from urllib.parse import quote

from .api import Api, ApiError, Transport, to_sandbox_error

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


def control(opts: Dict[str, Any], what: str, method: str, path: str, json_body: Any = None) -> Any:
    """One control-plane call, its refusal raised as an E2B-style exception."""
    try:
        if json_body is None:
            return _api(**opts).control(method, path)
        return _api(**opts).control(method, path, json_body=json_body)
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
    def delete(name: str, **opts: Any) -> bool:
        """Deletes the volume and every stored version; False when there is none."""
        return delete_resource(opts, _path(name), f"volume {name}")
