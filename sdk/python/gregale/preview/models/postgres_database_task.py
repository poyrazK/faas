from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define

from ..models.postgres_database_task_mode import PostgresDatabaseTaskMode, check_postgres_database_task_mode
from ..models.postgres_database_task_status import PostgresDatabaseTaskStatus, check_postgres_database_task_status
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.app_task_attach_info import AppTaskAttachInfo


T = TypeVar("T", bound="PostgresDatabaseTask")


@_attrs_define
class PostgresDatabaseTask:
    """One database task. attach is set only in the create response."""

    id: UUID
    database_id: str
    mode: PostgresDatabaseTaskMode
    script_sha256: str
    script_bytes: int
    max_rows: int
    timeout_seconds: int
    status: PostgresDatabaseTaskStatus
    created_at: datetime.datetime
    exit_code: int | Unset = UNSET
    failure_code: str | Unset = UNSET
    failure_message: str | Unset = UNSET
    cancel_requested_at: datetime.datetime | Unset = UNSET
    started_at: datetime.datetime | Unset = UNSET
    finished_at: datetime.datetime | Unset = UNSET
    attach: AppTaskAttachInfo | Unset = UNSET
    """One-time attach credential for an interactive app task. Returned only in the create response."""

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        database_id = self.database_id

        mode: str = self.mode

        script_sha256 = self.script_sha256

        script_bytes = self.script_bytes

        max_rows = self.max_rows

        timeout_seconds = self.timeout_seconds

        status: str = self.status

        created_at = self.created_at.isoformat()

        exit_code = self.exit_code

        failure_code = self.failure_code

        failure_message = self.failure_message

        cancel_requested_at: str | Unset = UNSET
        if not isinstance(self.cancel_requested_at, Unset):
            cancel_requested_at = self.cancel_requested_at.isoformat()

        started_at: str | Unset = UNSET
        if not isinstance(self.started_at, Unset):
            started_at = self.started_at.isoformat()

        finished_at: str | Unset = UNSET
        if not isinstance(self.finished_at, Unset):
            finished_at = self.finished_at.isoformat()

        attach: dict[str, Any] | Unset = UNSET
        if not isinstance(self.attach, Unset):
            attach = self.attach.to_dict()

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "id": id,
                "database_id": database_id,
                "mode": mode,
                "script_sha256": script_sha256,
                "script_bytes": script_bytes,
                "max_rows": max_rows,
                "timeout_seconds": timeout_seconds,
                "status": status,
                "created_at": created_at,
            }
        )
        if exit_code is not UNSET:
            field_dict["exit_code"] = exit_code
        if failure_code is not UNSET:
            field_dict["failure_code"] = failure_code
        if failure_message is not UNSET:
            field_dict["failure_message"] = failure_message
        if cancel_requested_at is not UNSET:
            field_dict["cancel_requested_at"] = cancel_requested_at
        if started_at is not UNSET:
            field_dict["started_at"] = started_at
        if finished_at is not UNSET:
            field_dict["finished_at"] = finished_at
        if attach is not UNSET:
            field_dict["attach"] = attach

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.app_task_attach_info import AppTaskAttachInfo

        d = dict(src_dict)
        id = UUID(d.pop("id"))

        database_id = d.pop("database_id")

        mode = check_postgres_database_task_mode(d.pop("mode"))

        script_sha256 = d.pop("script_sha256")

        script_bytes = d.pop("script_bytes")

        max_rows = d.pop("max_rows")

        timeout_seconds = d.pop("timeout_seconds")

        status = check_postgres_database_task_status(d.pop("status"))

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        exit_code = d.pop("exit_code", UNSET)

        failure_code = d.pop("failure_code", UNSET)

        failure_message = d.pop("failure_message", UNSET)

        _cancel_requested_at = d.pop("cancel_requested_at", UNSET)
        cancel_requested_at: datetime.datetime | Unset
        if isinstance(_cancel_requested_at, Unset):
            cancel_requested_at = UNSET
        else:
            cancel_requested_at = datetime.datetime.fromisoformat(_cancel_requested_at)

        _started_at = d.pop("started_at", UNSET)
        started_at: datetime.datetime | Unset
        if isinstance(_started_at, Unset):
            started_at = UNSET
        else:
            started_at = datetime.datetime.fromisoformat(_started_at)

        _finished_at = d.pop("finished_at", UNSET)
        finished_at: datetime.datetime | Unset
        if isinstance(_finished_at, Unset):
            finished_at = UNSET
        else:
            finished_at = datetime.datetime.fromisoformat(_finished_at)

        _attach = d.pop("attach", UNSET)
        attach: AppTaskAttachInfo | Unset
        if isinstance(_attach, Unset):
            attach = UNSET
        else:
            attach = AppTaskAttachInfo.from_dict(_attach)

        postgres_database_task = cls(
            id=id,
            database_id=database_id,
            mode=mode,
            script_sha256=script_sha256,
            script_bytes=script_bytes,
            max_rows=max_rows,
            timeout_seconds=timeout_seconds,
            status=status,
            created_at=created_at,
            exit_code=exit_code,
            failure_code=failure_code,
            failure_message=failure_message,
            cancel_requested_at=cancel_requested_at,
            started_at=started_at,
            finished_at=finished_at,
            attach=attach,
        )

        return postgres_database_task
