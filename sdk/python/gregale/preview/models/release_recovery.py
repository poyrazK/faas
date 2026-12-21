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
    from ..models.release_recovery_validation import ReleaseRecoveryValidation
    from ..models.release_recovery_validation_assessment import ReleaseRecoveryValidationAssessment
    from ..models.release_recovery_validation_target import ReleaseRecoveryValidationTarget


T = TypeVar("T", bound="ReleaseRecovery")


@_attrs_define
class ReleaseRecovery:
    """Release recovery."""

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

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_release_activation import ProjectReleaseActivation
        from ..models.release_recovery_validation import ReleaseRecoveryValidation
        from ..models.release_recovery_validation_assessment import ReleaseRecoveryValidationAssessment
        from ..models.release_recovery_validation_target import ReleaseRecoveryValidationTarget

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

        release_recovery = cls(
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
        )

        release_recovery.additional_properties = d
        return release_recovery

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
