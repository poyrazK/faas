from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_recovery_validation_schedule_status import (
    ReleaseRecoveryValidationScheduleStatus,
    check_release_recovery_validation_schedule_status,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="ReleaseRecoveryValidationSchedule")


@_attrs_define
class ReleaseRecoveryValidationSchedule:
    """Release recovery validation schedule."""

    status: ReleaseRecoveryValidationScheduleStatus
    ready_at: datetime.datetime | Unset = UNSET
    """Earliest time the post-fix conversion window is complete."""
    reason: str | Unset = UNSET
    """Reason a scheduled comparison could not finish."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        ready_at: str | Unset = UNSET
        if not isinstance(self.ready_at, Unset):
            ready_at = self.ready_at.isoformat()

        reason = self.reason

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
            }
        )
        if ready_at is not UNSET:
            field_dict["ready_at"] = ready_at
        if reason is not UNSET:
            field_dict["reason"] = reason

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        status = check_release_recovery_validation_schedule_status(d.pop("status"))

        _ready_at = d.pop("ready_at", UNSET)
        ready_at: datetime.datetime | Unset
        if isinstance(_ready_at, Unset):
            ready_at = UNSET
        else:
            ready_at = datetime.datetime.fromisoformat(_ready_at)

        reason = d.pop("reason", UNSET)

        release_recovery_validation_schedule = cls(
            status=status,
            ready_at=ready_at,
            reason=reason,
        )

        release_recovery_validation_schedule.additional_properties = d
        return release_recovery_validation_schedule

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
