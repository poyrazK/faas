from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.managed_postgres_restore_drill_row_check import ManagedPostgresRestoreDrillRowCheck


T = TypeVar("T", bound="PreviewManagedPostgresRestoreDrillScheduleUpdateRequest")


@_attrs_define
class PreviewManagedPostgresRestoreDrillScheduleUpdateRequest:
    """Proposes replacement checks without changing the active schedule."""

    checks: list[ManagedPostgresRestoreDrillRowCheck]
    every_seconds: int | Unset = UNSET
    """Proposed cadence in seconds. Omit to preserve the current cadence."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        checks = []
        for checks_item_data in self.checks:
            checks_item = checks_item_data.to_dict()
            checks.append(checks_item)

        every_seconds = self.every_seconds

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "checks": checks,
            }
        )
        if every_seconds is not UNSET:
            field_dict["every_seconds"] = every_seconds

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.managed_postgres_restore_drill_row_check import ManagedPostgresRestoreDrillRowCheck

        d = dict(src_dict)
        checks = []
        _checks = d.pop("checks")
        for checks_item_data in _checks:
            checks_item = ManagedPostgresRestoreDrillRowCheck.from_dict(checks_item_data)

            checks.append(checks_item)

        every_seconds = d.pop("every_seconds", UNSET)

        preview_managed_postgres_restore_drill_schedule_update_request = cls(
            checks=checks,
            every_seconds=every_seconds,
        )

        preview_managed_postgres_restore_drill_schedule_update_request.additional_properties = d
        return preview_managed_postgres_restore_drill_schedule_update_request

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
