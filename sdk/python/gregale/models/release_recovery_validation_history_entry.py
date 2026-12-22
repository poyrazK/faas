from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_recovery_validation_history_entry_window_days import (
    ReleaseRecoveryValidationHistoryEntryWindowDays,
    check_release_recovery_validation_history_entry_window_days,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_recovery_validation import ReleaseRecoveryValidation
    from ..models.release_recovery_validation_assessment import ReleaseRecoveryValidationAssessment
    from ..models.release_recovery_validation_target import ReleaseRecoveryValidationTarget


T = TypeVar("T", bound="ReleaseRecoveryValidationHistoryEntry")


@_attrs_define
class ReleaseRecoveryValidationHistoryEntry:
    """Release recovery validation history entry."""

    activation_id: UUID
    """The fix release activation measured by this comparison."""
    window_days: ReleaseRecoveryValidationHistoryEntryWindowDays
    """Full entry days in each period."""
    validation: ReleaseRecoveryValidation
    """Release recovery validation."""
    target: ReleaseRecoveryValidationTarget | Unset = UNSET
    """Release recovery validation target."""
    assessment: ReleaseRecoveryValidationAssessment | Unset = UNSET
    """Release recovery validation assessment."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        activation_id = str(self.activation_id)

        window_days: int = self.window_days

        validation = self.validation.to_dict()

        target: dict[str, Any] | Unset = UNSET
        if not isinstance(self.target, Unset):
            target = self.target.to_dict()

        assessment: dict[str, Any] | Unset = UNSET
        if not isinstance(self.assessment, Unset):
            assessment = self.assessment.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "activation_id": activation_id,
                "window_days": window_days,
                "validation": validation,
            }
        )
        if target is not UNSET:
            field_dict["target"] = target
        if assessment is not UNSET:
            field_dict["assessment"] = assessment

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_recovery_validation import ReleaseRecoveryValidation
        from ..models.release_recovery_validation_assessment import ReleaseRecoveryValidationAssessment
        from ..models.release_recovery_validation_target import ReleaseRecoveryValidationTarget

        d = dict(src_dict)
        activation_id = UUID(d.pop("activation_id"))

        window_days = check_release_recovery_validation_history_entry_window_days(d.pop("window_days"))

        validation = ReleaseRecoveryValidation.from_dict(d.pop("validation"))

        _target = d.pop("target", UNSET)
        target: ReleaseRecoveryValidationTarget | Unset
        if isinstance(_target, Unset):
            target = UNSET
        else:
            target = ReleaseRecoveryValidationTarget.from_dict(_target)

        _assessment = d.pop("assessment", UNSET)
        assessment: ReleaseRecoveryValidationAssessment | Unset
        if isinstance(_assessment, Unset):
            assessment = UNSET
        else:
            assessment = ReleaseRecoveryValidationAssessment.from_dict(_assessment)

        release_recovery_validation_history_entry = cls(
            activation_id=activation_id,
            window_days=window_days,
            validation=validation,
            target=target,
            assessment=assessment,
        )

        release_recovery_validation_history_entry.additional_properties = d
        return release_recovery_validation_history_entry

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
