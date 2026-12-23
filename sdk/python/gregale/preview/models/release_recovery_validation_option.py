from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_recovery_validation_option_days import (
    ReleaseRecoveryValidationOptionDays,
    check_release_recovery_validation_option_days,
)

T = TypeVar("T", bound="ReleaseRecoveryValidationOption")


@_attrs_define
class ReleaseRecoveryValidationOption:
    """Release recovery validation option."""

    days: ReleaseRecoveryValidationOptionDays
    ready_at: datetime.datetime
    """Earliest time both comparison periods have a complete conversion window."""
    available: bool
    """Retained events support the full comparison at the later of now and ready_at."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        days: int = self.days

        ready_at = self.ready_at.isoformat()

        available = self.available

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "days": days,
                "ready_at": ready_at,
                "available": available,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        days = check_release_recovery_validation_option_days(d.pop("days"))

        ready_at = datetime.datetime.fromisoformat(d.pop("ready_at"))

        available = d.pop("available")

        release_recovery_validation_option = cls(
            days=days,
            ready_at=ready_at,
            available=available,
        )

        release_recovery_validation_option.additional_properties = d
        return release_recovery_validation_option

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
