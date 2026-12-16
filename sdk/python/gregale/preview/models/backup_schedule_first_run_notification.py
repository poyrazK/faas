from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.backup_schedule_first_run_notification_status import (
    BackupScheduleFirstRunNotificationStatus,
    check_backup_schedule_first_run_notification_status,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="BackupScheduleFirstRunNotification")


@_attrs_define
class BackupScheduleFirstRunNotification:
    """Email delivery status for the reviewed schedule's first backup result."""

    status: BackupScheduleFirstRunNotificationStatus
    """Email is waiting for the backup result, queued for delivery, accepted by the mail provider, failed after
    retries, or skipped because there is no eligible owner."""
    sent_at: datetime.datetime | Unset = UNSET
    """Recorded acceptance time for a sent email."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        sent_at: str | Unset = UNSET
        if not isinstance(self.sent_at, Unset):
            sent_at = self.sent_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
            }
        )
        if sent_at is not UNSET:
            field_dict["sent_at"] = sent_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        status = check_backup_schedule_first_run_notification_status(d.pop("status"))

        _sent_at = d.pop("sent_at", UNSET)
        sent_at: datetime.datetime | Unset
        if isinstance(_sent_at, Unset):
            sent_at = UNSET
        else:
            sent_at = datetime.datetime.fromisoformat(_sent_at)

        backup_schedule_first_run_notification = cls(
            status=status,
            sent_at=sent_at,
        )

        backup_schedule_first_run_notification.additional_properties = d
        return backup_schedule_first_run_notification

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
