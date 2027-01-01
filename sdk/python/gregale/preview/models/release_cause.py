from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_cause_status import ReleaseCauseStatus, check_release_cause_status
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_cause_failure import ReleaseCauseFailure
    from ..models.release_cause_suspect import ReleaseCauseSuspect


T = TypeVar("T", bound="ReleaseCause")


@_attrs_define
class ReleaseCause:
    """What went wrong in a release and which of its changes likely caused it."""

    app: str
    deployment_id: UUID
    status: ReleaseCauseStatus
    summary: str
    rolled_back: bool
    """Traffic left this release for an earlier one."""
    failures: list[ReleaseCauseFailure]
    suspects: list[ReleaseCauseSuspect]
    """The changes with evidence against them, the likeliest first."""
    changes_checked: int
    """The changes whose files were compared with the failures."""
    total_changes: int
    revision: int | Unset = UNSET
    baseline_id: UUID | Unset = UNSET
    baseline_revision: int | Unset = UNSET
    rolled_back_at: datetime.datetime | Unset = UNSET
    reason: str | Unset = UNSET
    """Why it was rolled back, as the rollout recorded it."""
    other_changes: str | Unset = UNSET
    """The settings that changed with the code."""
    note: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app = self.app

        deployment_id = str(self.deployment_id)

        status: str = self.status

        summary = self.summary

        rolled_back = self.rolled_back

        failures = []
        for failures_item_data in self.failures:
            failures_item = failures_item_data.to_dict()
            failures.append(failures_item)

        suspects = []
        for suspects_item_data in self.suspects:
            suspects_item = suspects_item_data.to_dict()
            suspects.append(suspects_item)

        changes_checked = self.changes_checked

        total_changes = self.total_changes

        revision = self.revision

        baseline_id: str | Unset = UNSET
        if not isinstance(self.baseline_id, Unset):
            baseline_id = str(self.baseline_id)

        baseline_revision = self.baseline_revision

        rolled_back_at: str | Unset = UNSET
        if not isinstance(self.rolled_back_at, Unset):
            rolled_back_at = self.rolled_back_at.isoformat()

        reason = self.reason

        other_changes = self.other_changes

        note = self.note

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app": app,
                "deployment_id": deployment_id,
                "status": status,
                "summary": summary,
                "rolled_back": rolled_back,
                "failures": failures,
                "suspects": suspects,
                "changes_checked": changes_checked,
                "total_changes": total_changes,
            }
        )
        if revision is not UNSET:
            field_dict["revision"] = revision
        if baseline_id is not UNSET:
            field_dict["baseline_id"] = baseline_id
        if baseline_revision is not UNSET:
            field_dict["baseline_revision"] = baseline_revision
        if rolled_back_at is not UNSET:
            field_dict["rolled_back_at"] = rolled_back_at
        if reason is not UNSET:
            field_dict["reason"] = reason
        if other_changes is not UNSET:
            field_dict["other_changes"] = other_changes
        if note is not UNSET:
            field_dict["note"] = note

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_cause_failure import ReleaseCauseFailure
        from ..models.release_cause_suspect import ReleaseCauseSuspect

        d = dict(src_dict)
        app = d.pop("app")

        deployment_id = UUID(d.pop("deployment_id"))

        status = check_release_cause_status(d.pop("status"))

        summary = d.pop("summary")

        rolled_back = d.pop("rolled_back")

        failures = []
        _failures = d.pop("failures")
        for failures_item_data in _failures:
            failures_item = ReleaseCauseFailure.from_dict(failures_item_data)

            failures.append(failures_item)

        suspects = []
        _suspects = d.pop("suspects")
        for suspects_item_data in _suspects:
            suspects_item = ReleaseCauseSuspect.from_dict(suspects_item_data)

            suspects.append(suspects_item)

        changes_checked = d.pop("changes_checked")

        total_changes = d.pop("total_changes")

        revision = d.pop("revision", UNSET)

        _baseline_id = d.pop("baseline_id", UNSET)
        baseline_id: UUID | Unset
        if isinstance(_baseline_id, Unset):
            baseline_id = UNSET
        else:
            baseline_id = UUID(_baseline_id)

        baseline_revision = d.pop("baseline_revision", UNSET)

        _rolled_back_at = d.pop("rolled_back_at", UNSET)
        rolled_back_at: datetime.datetime | Unset
        if isinstance(_rolled_back_at, Unset):
            rolled_back_at = UNSET
        else:
            rolled_back_at = datetime.datetime.fromisoformat(_rolled_back_at)

        reason = d.pop("reason", UNSET)

        other_changes = d.pop("other_changes", UNSET)

        note = d.pop("note", UNSET)

        release_cause = cls(
            app=app,
            deployment_id=deployment_id,
            status=status,
            summary=summary,
            rolled_back=rolled_back,
            failures=failures,
            suspects=suspects,
            changes_checked=changes_checked,
            total_changes=total_changes,
            revision=revision,
            baseline_id=baseline_id,
            baseline_revision=baseline_revision,
            rolled_back_at=rolled_back_at,
            reason=reason,
            other_changes=other_changes,
            note=note,
        )

        release_cause.additional_properties = d
        return release_cause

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
