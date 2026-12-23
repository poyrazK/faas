from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_retention_assessment_status import (
    ReleaseRetentionAssessmentStatus,
    check_release_retention_assessment_status,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="ReleaseRetentionAssessment")


@_attrs_define
class ReleaseRetentionAssessment:
    """Release retention assessment."""

    status: ReleaseRetentionAssessmentStatus
    observed_improvement_pp: float | Unset = UNSET
    """After minus before return rate in percentage points when both groups have eligible accounts."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        observed_improvement_pp = self.observed_improvement_pp

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
            }
        )
        if observed_improvement_pp is not UNSET:
            field_dict["observed_improvement_pp"] = observed_improvement_pp

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        status = check_release_retention_assessment_status(d.pop("status"))

        observed_improvement_pp = d.pop("observed_improvement_pp", UNSET)

        release_retention_assessment = cls(
            status=status,
            observed_improvement_pp=observed_improvement_pp,
        )

        release_retention_assessment.additional_properties = d
        return release_retention_assessment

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
