from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_recovery_validation_window_days import (
    ReleaseRecoveryValidationWindowDays,
    check_release_recovery_validation_window_days,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.project_release_activation import ProjectReleaseActivation
    from ..models.release_recovery_progress import ReleaseRecoveryProgress
    from ..models.release_recovery_validation import ReleaseRecoveryValidation
    from ..models.release_recovery_validation_assessment import ReleaseRecoveryValidationAssessment
    from ..models.release_recovery_validation_history_entry import ReleaseRecoveryValidationHistoryEntry
    from ..models.release_recovery_validation_schedule import ReleaseRecoveryValidationSchedule
    from ..models.release_recovery_validation_setup import ReleaseRecoveryValidationSetup
    from ..models.release_recovery_validation_target import ReleaseRecoveryValidationTarget
    from ..models.release_retention_capture import ReleaseRetentionCapture


T = TypeVar("T", bound="ReleaseRecoveryDetail")


@_attrs_define
class ReleaseRecoveryDetail:
    """Release recovery detail."""

    id: UUID
    """Fixed cohort ID."""
    review_id: UUID
    name: str
    captured_at: datetime.datetime
    accounts: int
    """Number of accounts captured in the fixed cohort."""
    path: str
    """Captured next-event path."""
    step: int
    """One-based step before the missed step."""
    recovery_event: str
    """Event on the missed step of the original saved funnel."""
    segment_index: int | Unset = UNSET
    fix: ProjectReleaseActivation | Unset = UNSET
    """A committed switch of the project release graph."""
    validation: ReleaseRecoveryValidation | Unset = UNSET
    """Release recovery validation."""
    validation_target: ReleaseRecoveryValidationTarget | Unset = UNSET
    """Release recovery validation target."""
    validation_assessment: ReleaseRecoveryValidationAssessment | Unset = UNSET
    """Release recovery validation assessment."""
    validation_window_days: ReleaseRecoveryValidationWindowDays | Unset = UNSET
    """Full entry days per period for the selected fix."""
    progress: ReleaseRecoveryProgress | Unset = UNSET
    """Release recovery progress."""
    validation_schedule: ReleaseRecoveryValidationSchedule | Unset = UNSET
    """Release recovery validation schedule."""
    validation_setup: ReleaseRecoveryValidationSetup | Unset = UNSET
    """Release recovery validation setup."""
    validation_history: list[ReleaseRecoveryValidationHistoryEntry] | Unset = UNSET
    """Completed comparisons for earlier fixes, newest first by save time."""
    retention_captures: list[ReleaseRetentionCapture] | Unset = UNSET
    """Capture status for scheduled retention comparisons on the current fix and previous fixes."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        review_id = str(self.review_id)

        name = self.name

        captured_at = self.captured_at.isoformat()

        accounts = self.accounts

        path = self.path

        step = self.step

        recovery_event = self.recovery_event

        segment_index = self.segment_index

        fix: dict[str, Any] | Unset = UNSET
        if not isinstance(self.fix, Unset):
            fix = self.fix.to_dict()

        validation: dict[str, Any] | Unset = UNSET
        if not isinstance(self.validation, Unset):
            validation = self.validation.to_dict()

        validation_target: dict[str, Any] | Unset = UNSET
        if not isinstance(self.validation_target, Unset):
            validation_target = self.validation_target.to_dict()

        validation_assessment: dict[str, Any] | Unset = UNSET
        if not isinstance(self.validation_assessment, Unset):
            validation_assessment = self.validation_assessment.to_dict()

        validation_window_days: int | Unset = UNSET
        if not isinstance(self.validation_window_days, Unset):
            validation_window_days = self.validation_window_days

        progress: dict[str, Any] | Unset = UNSET
        if not isinstance(self.progress, Unset):
            progress = self.progress.to_dict()

        validation_schedule: dict[str, Any] | Unset = UNSET
        if not isinstance(self.validation_schedule, Unset):
            validation_schedule = self.validation_schedule.to_dict()

        validation_setup: dict[str, Any] | Unset = UNSET
        if not isinstance(self.validation_setup, Unset):
            validation_setup = self.validation_setup.to_dict()

        validation_history: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.validation_history, Unset):
            validation_history = []
            for validation_history_item_data in self.validation_history:
                validation_history_item = validation_history_item_data.to_dict()
                validation_history.append(validation_history_item)

        retention_captures: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.retention_captures, Unset):
            retention_captures = []
            for retention_captures_item_data in self.retention_captures:
                retention_captures_item = retention_captures_item_data.to_dict()
                retention_captures.append(retention_captures_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "review_id": review_id,
                "name": name,
                "captured_at": captured_at,
                "accounts": accounts,
                "path": path,
                "step": step,
                "recovery_event": recovery_event,
            }
        )
        if segment_index is not UNSET:
            field_dict["segment_index"] = segment_index
        if fix is not UNSET:
            field_dict["fix"] = fix
        if validation is not UNSET:
            field_dict["validation"] = validation
        if validation_target is not UNSET:
            field_dict["validation_target"] = validation_target
        if validation_assessment is not UNSET:
            field_dict["validation_assessment"] = validation_assessment
        if validation_window_days is not UNSET:
            field_dict["validation_window_days"] = validation_window_days
        if progress is not UNSET:
            field_dict["progress"] = progress
        if validation_schedule is not UNSET:
            field_dict["validation_schedule"] = validation_schedule
        if validation_setup is not UNSET:
            field_dict["validation_setup"] = validation_setup
        if validation_history is not UNSET:
            field_dict["validation_history"] = validation_history
        if retention_captures is not UNSET:
            field_dict["retention_captures"] = retention_captures

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_release_activation import ProjectReleaseActivation
        from ..models.release_recovery_progress import ReleaseRecoveryProgress
        from ..models.release_recovery_validation import ReleaseRecoveryValidation
        from ..models.release_recovery_validation_assessment import ReleaseRecoveryValidationAssessment
        from ..models.release_recovery_validation_history_entry import ReleaseRecoveryValidationHistoryEntry
        from ..models.release_recovery_validation_schedule import ReleaseRecoveryValidationSchedule
        from ..models.release_recovery_validation_setup import ReleaseRecoveryValidationSetup
        from ..models.release_recovery_validation_target import ReleaseRecoveryValidationTarget
        from ..models.release_retention_capture import ReleaseRetentionCapture

        d = dict(src_dict)
        id = UUID(d.pop("id"))

        review_id = UUID(d.pop("review_id"))

        name = d.pop("name")

        captured_at = datetime.datetime.fromisoformat(d.pop("captured_at"))

        accounts = d.pop("accounts")

        path = d.pop("path")

        step = d.pop("step")

        recovery_event = d.pop("recovery_event")

        segment_index = d.pop("segment_index", UNSET)

        _fix = d.pop("fix", UNSET)
        fix: ProjectReleaseActivation | Unset
        if isinstance(_fix, Unset):
            fix = UNSET
        else:
            fix = ProjectReleaseActivation.from_dict(_fix)

        _validation = d.pop("validation", UNSET)
        validation: ReleaseRecoveryValidation | Unset
        if isinstance(_validation, Unset):
            validation = UNSET
        else:
            validation = ReleaseRecoveryValidation.from_dict(_validation)

        _validation_target = d.pop("validation_target", UNSET)
        validation_target: ReleaseRecoveryValidationTarget | Unset
        if isinstance(_validation_target, Unset):
            validation_target = UNSET
        else:
            validation_target = ReleaseRecoveryValidationTarget.from_dict(_validation_target)

        _validation_assessment = d.pop("validation_assessment", UNSET)
        validation_assessment: ReleaseRecoveryValidationAssessment | Unset
        if isinstance(_validation_assessment, Unset):
            validation_assessment = UNSET
        else:
            validation_assessment = ReleaseRecoveryValidationAssessment.from_dict(_validation_assessment)

        _validation_window_days = d.pop("validation_window_days", UNSET)
        validation_window_days: ReleaseRecoveryValidationWindowDays | Unset
        if isinstance(_validation_window_days, Unset):
            validation_window_days = UNSET
        else:
            validation_window_days = check_release_recovery_validation_window_days(_validation_window_days)

        _progress = d.pop("progress", UNSET)
        progress: ReleaseRecoveryProgress | Unset
        if isinstance(_progress, Unset):
            progress = UNSET
        else:
            progress = ReleaseRecoveryProgress.from_dict(_progress)

        _validation_schedule = d.pop("validation_schedule", UNSET)
        validation_schedule: ReleaseRecoveryValidationSchedule | Unset
        if isinstance(_validation_schedule, Unset):
            validation_schedule = UNSET
        else:
            validation_schedule = ReleaseRecoveryValidationSchedule.from_dict(_validation_schedule)

        _validation_setup = d.pop("validation_setup", UNSET)
        validation_setup: ReleaseRecoveryValidationSetup | Unset
        if isinstance(_validation_setup, Unset):
            validation_setup = UNSET
        else:
            validation_setup = ReleaseRecoveryValidationSetup.from_dict(_validation_setup)

        _validation_history = d.pop("validation_history", UNSET)
        validation_history: list[ReleaseRecoveryValidationHistoryEntry] | Unset = UNSET
        if _validation_history is not UNSET:
            validation_history = []
            for validation_history_item_data in _validation_history:
                validation_history_item = ReleaseRecoveryValidationHistoryEntry.from_dict(validation_history_item_data)

                validation_history.append(validation_history_item)

        _retention_captures = d.pop("retention_captures", UNSET)
        retention_captures: list[ReleaseRetentionCapture] | Unset = UNSET
        if _retention_captures is not UNSET:
            retention_captures = []
            for retention_captures_item_data in _retention_captures:
                retention_captures_item = ReleaseRetentionCapture.from_dict(retention_captures_item_data)

                retention_captures.append(retention_captures_item)

        release_recovery_detail = cls(
            id=id,
            review_id=review_id,
            name=name,
            captured_at=captured_at,
            accounts=accounts,
            path=path,
            step=step,
            recovery_event=recovery_event,
            segment_index=segment_index,
            fix=fix,
            validation=validation,
            validation_target=validation_target,
            validation_assessment=validation_assessment,
            validation_window_days=validation_window_days,
            progress=progress,
            validation_schedule=validation_schedule,
            validation_setup=validation_setup,
            validation_history=validation_history,
            retention_captures=retention_captures,
        )

        release_recovery_detail.additional_properties = d
        return release_recovery_detail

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
