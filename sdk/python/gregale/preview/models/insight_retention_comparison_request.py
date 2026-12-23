from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.insight_retention_request import InsightRetentionRequest


T = TypeVar("T", bound="InsightRetentionComparisonRequest")


@_attrs_define
class InsightRetentionComparisonRequest:
    """Insight retention comparison request."""

    retention: InsightRetentionRequest
    """A retention query."""
    baseline_cohort_id: UUID
    """A different saved account cohort in the same environment."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        retention = self.retention.to_dict()

        baseline_cohort_id = str(self.baseline_cohort_id)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "retention": retention,
                "baseline_cohort_id": baseline_cohort_id,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.insight_retention_request import InsightRetentionRequest

        d = dict(src_dict)
        retention = InsightRetentionRequest.from_dict(d.pop("retention"))

        baseline_cohort_id = UUID(d.pop("baseline_cohort_id"))

        insight_retention_comparison_request = cls(
            retention=retention,
            baseline_cohort_id=baseline_cohort_id,
        )

        insight_retention_comparison_request.additional_properties = d
        return insight_retention_comparison_request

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
