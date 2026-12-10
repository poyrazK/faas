from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="ManagedPostgresRecoveryAlertPolicy")


@_attrs_define
class ManagedPostgresRecoveryAlertPolicy:
    """Freshness, schedule-blocker and portable backup thresholds for recovery alerts."""

    max_age_seconds: int
    blocked_after_seconds: int
    backup_grace_seconds: int | Unset = UNSET
    """Set 60 to 86400 seconds to opt in to portable backup alerts. Set 0 to disable or omit to preserve the
    setting."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        max_age_seconds = self.max_age_seconds

        blocked_after_seconds = self.blocked_after_seconds

        backup_grace_seconds = self.backup_grace_seconds

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "max_age_seconds": max_age_seconds,
                "blocked_after_seconds": blocked_after_seconds,
            }
        )
        if backup_grace_seconds is not UNSET:
            field_dict["backup_grace_seconds"] = backup_grace_seconds

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        max_age_seconds = d.pop("max_age_seconds")

        blocked_after_seconds = d.pop("blocked_after_seconds")

        backup_grace_seconds = d.pop("backup_grace_seconds", UNSET)

        managed_postgres_recovery_alert_policy = cls(
            max_age_seconds=max_age_seconds,
            blocked_after_seconds=blocked_after_seconds,
            backup_grace_seconds=backup_grace_seconds,
        )

        managed_postgres_recovery_alert_policy.additional_properties = d
        return managed_postgres_recovery_alert_policy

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
