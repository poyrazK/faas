from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="SetManagedPostgresRestoreDrillScheduleRequest")


@_attrs_define
class SetManagedPostgresRestoreDrillScheduleRequest:
    """The requested restore drill cadence and optional table to check on each copy."""

    every_seconds: int
    """Fixed cadence in seconds. The first slot is due one cadence after enabling or changing the schedule."""
    expect_table: str | Unset = UNSET
    """Optional unquoted schema.table to verify in the private restore copy."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        every_seconds = self.every_seconds

        expect_table = self.expect_table

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "every_seconds": every_seconds,
            }
        )
        if expect_table is not UNSET:
            field_dict["expect_table"] = expect_table

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        every_seconds = d.pop("every_seconds")

        expect_table = d.pop("expect_table", UNSET)

        set_managed_postgres_restore_drill_schedule_request = cls(
            every_seconds=every_seconds,
            expect_table=expect_table,
        )

        set_managed_postgres_restore_drill_schedule_request.additional_properties = d
        return set_managed_postgres_restore_drill_schedule_request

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
