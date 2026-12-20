from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.managed_postgres_restore_drill_row_check import ManagedPostgresRestoreDrillRowCheck


T = TypeVar("T", bound="SetManagedPostgresRestoreDrillScheduleRequest")


@_attrs_define
class SetManagedPostgresRestoreDrillScheduleRequest:
    """The requested restore drill cadence and checks to run on each copy."""

    every_seconds: int
    """Fixed cadence in seconds. The first slot is due one cadence after enabling or changing the schedule."""
    expect_table: str | Unset = UNSET
    """Optional unquoted schema.table to verify in the private restore copy."""
    create_only: bool | Unset = UNSET
    """Return a conflict if a schedule already exists."""
    checks: list[ManagedPostgresRestoreDrillRowCheck] | Unset = UNSET
    """Named row checks for each drill. Omit to configure a schedule without row checks."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        every_seconds = self.every_seconds

        expect_table = self.expect_table

        create_only = self.create_only

        checks: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.checks, Unset):
            checks = []
            for checks_item_data in self.checks:
                checks_item = checks_item_data.to_dict()
                checks.append(checks_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "every_seconds": every_seconds,
            }
        )
        if expect_table is not UNSET:
            field_dict["expect_table"] = expect_table
        if create_only is not UNSET:
            field_dict["create_only"] = create_only
        if checks is not UNSET:
            field_dict["checks"] = checks

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.managed_postgres_restore_drill_row_check import ManagedPostgresRestoreDrillRowCheck

        d = dict(src_dict)
        every_seconds = d.pop("every_seconds")

        expect_table = d.pop("expect_table", UNSET)

        create_only = d.pop("create_only", UNSET)

        _checks = d.pop("checks", UNSET)
        checks: list[ManagedPostgresRestoreDrillRowCheck] | Unset = UNSET
        if _checks is not UNSET:
            checks = []
            for checks_item_data in _checks:
                checks_item = ManagedPostgresRestoreDrillRowCheck.from_dict(checks_item_data)

                checks.append(checks_item)

        set_managed_postgres_restore_drill_schedule_request = cls(
            every_seconds=every_seconds,
            expect_table=expect_table,
            create_only=create_only,
            checks=checks,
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
