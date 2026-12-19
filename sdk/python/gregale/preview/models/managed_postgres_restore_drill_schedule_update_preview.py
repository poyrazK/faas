from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.managed_postgres_restore_drill_schedule_update_preview_strict_evidence import (
    ManagedPostgresRestoreDrillScheduleUpdatePreviewStrictEvidence,
    check_managed_postgres_restore_drill_schedule_update_preview_strict_evidence,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.managed_postgres_restore_drill_check_changes import ManagedPostgresRestoreDrillCheckChanges


T = TypeVar("T", bound="ManagedPostgresRestoreDrillScheduleUpdatePreview")


@_attrs_define
class ManagedPostgresRestoreDrillScheduleUpdatePreview:
    """Proposed configuration and exact CLI arguments for applying a partial schedule update."""

    every_seconds: int
    next_due_at: datetime.datetime
    """Projected next slot if applied at preview time."""
    check_names: list[str]
    """Names of the row checks that would remain."""
    changes_revision: bool
    strict_evidence: ManagedPostgresRestoreDrillScheduleUpdatePreviewStrictEvidence
    apply_command_args: list[str]
    """CLI arguments that apply the edit to the revision shown by the schedule."""
    review_digest: str | Unset = UNSET
    """Digest of the proposed checks and cadence against the reviewed revision."""
    check_changes: ManagedPostgresRestoreDrillCheckChanges | Unset = UNSET
    """Check names and relative order changes, without input key values."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        every_seconds = self.every_seconds

        next_due_at = self.next_due_at.isoformat()

        check_names = self.check_names

        changes_revision = self.changes_revision

        strict_evidence: str = self.strict_evidence

        apply_command_args = self.apply_command_args

        review_digest = self.review_digest

        check_changes: dict[str, Any] | Unset = UNSET
        if not isinstance(self.check_changes, Unset):
            check_changes = self.check_changes.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "every_seconds": every_seconds,
                "next_due_at": next_due_at,
                "check_names": check_names,
                "changes_revision": changes_revision,
                "strict_evidence": strict_evidence,
                "apply_command_args": apply_command_args,
            }
        )
        if review_digest is not UNSET:
            field_dict["review_digest"] = review_digest
        if check_changes is not UNSET:
            field_dict["check_changes"] = check_changes

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.managed_postgres_restore_drill_check_changes import ManagedPostgresRestoreDrillCheckChanges

        d = dict(src_dict)
        every_seconds = d.pop("every_seconds")

        next_due_at = datetime.datetime.fromisoformat(d.pop("next_due_at"))

        check_names = cast(list[str], d.pop("check_names"))

        changes_revision = d.pop("changes_revision")

        strict_evidence = check_managed_postgres_restore_drill_schedule_update_preview_strict_evidence(
            d.pop("strict_evidence")
        )

        apply_command_args = cast(list[str], d.pop("apply_command_args"))

        review_digest = d.pop("review_digest", UNSET)

        _check_changes = d.pop("check_changes", UNSET)
        check_changes: ManagedPostgresRestoreDrillCheckChanges | Unset
        if isinstance(_check_changes, Unset):
            check_changes = UNSET
        else:
            check_changes = ManagedPostgresRestoreDrillCheckChanges.from_dict(_check_changes)

        managed_postgres_restore_drill_schedule_update_preview = cls(
            every_seconds=every_seconds,
            next_due_at=next_due_at,
            check_names=check_names,
            changes_revision=changes_revision,
            strict_evidence=strict_evidence,
            apply_command_args=apply_command_args,
            review_digest=review_digest,
            check_changes=check_changes,
        )

        managed_postgres_restore_drill_schedule_update_preview.additional_properties = d
        return managed_postgres_restore_drill_schedule_update_preview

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
