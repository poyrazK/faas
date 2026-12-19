from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.managed_postgres_restore_drill_row_check import ManagedPostgresRestoreDrillRowCheck


T = TypeVar("T", bound="UpdateManagedPostgresRestoreDrillScheduleRequest")


@_attrs_define
class UpdateManagedPostgresRestoreDrillScheduleRequest:
    """Edits an active restore drill schedule. Supply a cadence, replacement checks with a review digest, or clear_checks
    true.

    """

    schedule_revision: UUID
    """The active schedule revision reviewed in the preview."""
    every_seconds: int | Unset = UNSET
    """New cadence in seconds. Omit to preserve the current cadence."""
    clear_checks: bool | Unset = UNSET
    """Remove saved row checks when true."""
    checks: list[ManagedPostgresRestoreDrillRowCheck] | Unset = UNSET
    """Replacement named row checks. Omit clear_checks when replacing checks."""
    review_digest: str | Unset = UNSET
    """Required when replacing checks. Use the digest from the matching preview."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        schedule_revision = str(self.schedule_revision)

        every_seconds = self.every_seconds

        clear_checks = self.clear_checks

        checks: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.checks, Unset):
            checks = []
            for checks_item_data in self.checks:
                checks_item = checks_item_data.to_dict()
                checks.append(checks_item)

        review_digest = self.review_digest

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "schedule_revision": schedule_revision,
            }
        )
        if every_seconds is not UNSET:
            field_dict["every_seconds"] = every_seconds
        if clear_checks is not UNSET:
            field_dict["clear_checks"] = clear_checks
        if checks is not UNSET:
            field_dict["checks"] = checks
        if review_digest is not UNSET:
            field_dict["review_digest"] = review_digest

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.managed_postgres_restore_drill_row_check import ManagedPostgresRestoreDrillRowCheck

        d = dict(src_dict)
        schedule_revision = UUID(d.pop("schedule_revision"))

        every_seconds = d.pop("every_seconds", UNSET)

        clear_checks = d.pop("clear_checks", UNSET)

        _checks = d.pop("checks", UNSET)
        checks: list[ManagedPostgresRestoreDrillRowCheck] | Unset = UNSET
        if _checks is not UNSET:
            checks = []
            for checks_item_data in _checks:
                checks_item = ManagedPostgresRestoreDrillRowCheck.from_dict(checks_item_data)

                checks.append(checks_item)

        review_digest = d.pop("review_digest", UNSET)

        update_managed_postgres_restore_drill_schedule_request = cls(
            schedule_revision=schedule_revision,
            every_seconds=every_seconds,
            clear_checks=clear_checks,
            checks=checks,
            review_digest=review_digest,
        )

        update_managed_postgres_restore_drill_schedule_request.additional_properties = d
        return update_managed_postgres_restore_drill_schedule_request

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
