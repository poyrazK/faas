from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_recovery_validation_assessment_status import (
    ReleaseRecoveryValidationAssessmentStatus,
    check_release_recovery_validation_assessment_status,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="ReleaseRecoveryValidationAssessment")


@_attrs_define
class ReleaseRecoveryValidationAssessment:
    """Release recovery validation assessment."""

    status: ReleaseRecoveryValidationAssessmentStatus
    observed_reduction_pp: float | Unset = UNSET
    """Before minus after drop-off rate in percentage points when both rates are defined."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        observed_reduction_pp = self.observed_reduction_pp

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
            }
        )
        if observed_reduction_pp is not UNSET:
            field_dict["observed_reduction_pp"] = observed_reduction_pp

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        status = check_release_recovery_validation_assessment_status(d.pop("status"))

        observed_reduction_pp = d.pop("observed_reduction_pp", UNSET)

        release_recovery_validation_assessment = cls(
            status=status,
            observed_reduction_pp=observed_reduction_pp,
        )

        release_recovery_validation_assessment.additional_properties = d
        return release_recovery_validation_assessment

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
