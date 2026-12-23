from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.database_restore_switch_rehearsal_cleanup import (
    DatabaseRestoreSwitchRehearsalCleanup,
    check_database_restore_switch_rehearsal_cleanup,
)
from ..models.database_restore_switch_rehearsal_status import (
    DatabaseRestoreSwitchRehearsalStatus,
    check_database_restore_switch_rehearsal_status,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="DatabaseRestoreSwitchRehearsal")


@_attrs_define
class DatabaseRestoreSwitchRehearsal:
    """Completed app rehearsal evidence attached to a reviewed PostgreSQL restore switch."""

    run_id: UUID
    status: DatabaseRestoreSwitchRehearsalStatus
    code: str
    detail: str
    next_action: str | Unset = UNSET
    run_status: str | Unset = UNSET
    http_status: int | Unset = UNSET
    body_matched: bool | Unset = UNSET
    cleanup: DatabaseRestoreSwitchRehearsalCleanup | Unset = UNSET
    finished_at: datetime.datetime | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        run_id = str(self.run_id)

        status: str = self.status

        code = self.code

        detail = self.detail

        next_action = self.next_action

        run_status = self.run_status

        http_status = self.http_status

        body_matched = self.body_matched

        cleanup: str | Unset = UNSET
        if not isinstance(self.cleanup, Unset):
            cleanup = self.cleanup

        finished_at: str | Unset = UNSET
        if not isinstance(self.finished_at, Unset):
            finished_at = self.finished_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "run_id": run_id,
                "status": status,
                "code": code,
                "detail": detail,
            }
        )
        if next_action is not UNSET:
            field_dict["next_action"] = next_action
        if run_status is not UNSET:
            field_dict["run_status"] = run_status
        if http_status is not UNSET:
            field_dict["http_status"] = http_status
        if body_matched is not UNSET:
            field_dict["body_matched"] = body_matched
        if cleanup is not UNSET:
            field_dict["cleanup"] = cleanup
        if finished_at is not UNSET:
            field_dict["finished_at"] = finished_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        run_id = UUID(d.pop("run_id"))

        status = check_database_restore_switch_rehearsal_status(d.pop("status"))

        code = d.pop("code")

        detail = d.pop("detail")

        next_action = d.pop("next_action", UNSET)

        run_status = d.pop("run_status", UNSET)

        http_status = d.pop("http_status", UNSET)

        body_matched = d.pop("body_matched", UNSET)

        _cleanup = d.pop("cleanup", UNSET)
        cleanup: DatabaseRestoreSwitchRehearsalCleanup | Unset
        if isinstance(_cleanup, Unset):
            cleanup = UNSET
        else:
            cleanup = check_database_restore_switch_rehearsal_cleanup(_cleanup)

        _finished_at = d.pop("finished_at", UNSET)
        finished_at: datetime.datetime | Unset
        if isinstance(_finished_at, Unset):
            finished_at = UNSET
        else:
            finished_at = datetime.datetime.fromisoformat(_finished_at)

        database_restore_switch_rehearsal = cls(
            run_id=run_id,
            status=status,
            code=code,
            detail=detail,
            next_action=next_action,
            run_status=run_status,
            http_status=http_status,
            body_matched=body_matched,
            cleanup=cleanup,
            finished_at=finished_at,
        )

        database_restore_switch_rehearsal.additional_properties = d
        return database_restore_switch_rehearsal

    @property
    def additional_keys(self) -> list[str]:
        return list(self.additional_properties.keys())

    def __getitem__(self, key: str) -> Any:
        return self.additional_properties[key]

    def __setitem__(self, key: str, value: Any) -> None:
        self.additional_properties[key] = value

    def __delitem__(self, key: str) -> None:
        del self.additional_properties[key]

    def __contains__(self, key: str) -> bool:
        return key in self.additional_properties
