from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define

from ..models.create_postgres_database_task_request_mode import (
    CreatePostgresDatabaseTaskRequestMode,
    check_create_postgres_database_task_request_mode,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="CreatePostgresDatabaseTaskRequest")


@_attrs_define
class CreatePostgresDatabaseTaskRequest:
    """A database task request. The script travels over the attach session; the request names its SHA-256 and size."""

    mode: CreatePostgresDatabaseTaskRequestMode
    """read: one statement in a READ ONLY transaction that is rolled back. write: the script in autocommit mode;
    needs postgres:manage."""
    script_sha256: str
    """The script's SHA-256 in lowercase hex."""
    script_bytes: int
    max_rows: int | Unset = UNSET
    """Rows kept per result; default 500."""
    timeout_seconds: int | Unset = UNSET
    """Statement timeout; default 30 in read mode and 600 in write mode."""

    def to_dict(self) -> dict[str, Any]:
        mode: str = self.mode

        script_sha256 = self.script_sha256

        script_bytes = self.script_bytes

        max_rows = self.max_rows

        timeout_seconds = self.timeout_seconds

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "mode": mode,
                "script_sha256": script_sha256,
                "script_bytes": script_bytes,
            }
        )
        if max_rows is not UNSET:
            field_dict["max_rows"] = max_rows
        if timeout_seconds is not UNSET:
            field_dict["timeout_seconds"] = timeout_seconds

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        mode = check_create_postgres_database_task_request_mode(d.pop("mode"))

        script_sha256 = d.pop("script_sha256")

        script_bytes = d.pop("script_bytes")

        max_rows = d.pop("max_rows", UNSET)

        timeout_seconds = d.pop("timeout_seconds", UNSET)

        create_postgres_database_task_request = cls(
            mode=mode,
            script_sha256=script_sha256,
            script_bytes=script_bytes,
            max_rows=max_rows,
            timeout_seconds=timeout_seconds,
        )

        return create_postgres_database_task_request
