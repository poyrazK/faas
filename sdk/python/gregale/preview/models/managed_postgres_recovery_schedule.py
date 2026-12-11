from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.managed_postgres_recovery_schedule_status import (
    ManagedPostgresRecoveryScheduleStatus,
    check_managed_postgres_recovery_schedule_status,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="ManagedPostgresRecoverySchedule")


@_attrs_define
class ManagedPostgresRecoverySchedule:
    """The next scheduled recovery drill and any blocker that delays it."""

    status: ManagedPostgresRecoveryScheduleStatus
    next_due_at: datetime.datetime
    retry_at: datetime.datetime | Unset = UNSET
    code: str | Unset = UNSET
    next_action: str | Unset = UNSET
    last_run_id: UUID | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        next_due_at = self.next_due_at.isoformat()

        retry_at: str | Unset = UNSET
        if not isinstance(self.retry_at, Unset):
            retry_at = self.retry_at.isoformat()

        code = self.code

        next_action = self.next_action

        last_run_id: str | Unset = UNSET
        if not isinstance(self.last_run_id, Unset):
            last_run_id = str(self.last_run_id)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "next_due_at": next_due_at,
            }
        )
        if retry_at is not UNSET:
            field_dict["retry_at"] = retry_at
        if code is not UNSET:
            field_dict["code"] = code
        if next_action is not UNSET:
            field_dict["next_action"] = next_action
        if last_run_id is not UNSET:
            field_dict["last_run_id"] = last_run_id

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        status = check_managed_postgres_recovery_schedule_status(d.pop("status"))

        next_due_at = datetime.datetime.fromisoformat(d.pop("next_due_at"))

        _retry_at = d.pop("retry_at", UNSET)
        retry_at: datetime.datetime | Unset
        if isinstance(_retry_at, Unset):
            retry_at = UNSET
        else:
            retry_at = datetime.datetime.fromisoformat(_retry_at)

        code = d.pop("code", UNSET)

        next_action = d.pop("next_action", UNSET)

        _last_run_id = d.pop("last_run_id", UNSET)
        last_run_id: UUID | Unset
        if isinstance(_last_run_id, Unset):
            last_run_id = UNSET
        else:
            last_run_id = UUID(_last_run_id)

        managed_postgres_recovery_schedule = cls(
            status=status,
            next_due_at=next_due_at,
            retry_at=retry_at,
            code=code,
            next_action=next_action,
            last_run_id=last_run_id,
        )

        managed_postgres_recovery_schedule.additional_properties = d
        return managed_postgres_recovery_schedule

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
