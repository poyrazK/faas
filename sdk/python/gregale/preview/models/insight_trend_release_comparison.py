from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.insight_trend_period_series import InsightTrendPeriodSeries
    from ..models.project_release_activation import ProjectReleaseActivation


T = TypeVar("T", bound="InsightTrendReleaseComparison")


@_attrs_define
class InsightTrendReleaseComparison:
    """Insight trend release comparison."""

    activation: ProjectReleaseActivation
    """A committed switch of the project release graph."""
    before: InsightTrendPeriodSeries
    """Insight trend period series."""
    after: InsightTrendPeriodSeries
    """Insight trend period series."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        activation = self.activation.to_dict()

        before = self.before.to_dict()

        after = self.after.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "activation": activation,
                "before": before,
                "after": after,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.insight_trend_period_series import InsightTrendPeriodSeries
        from ..models.project_release_activation import ProjectReleaseActivation

        d = dict(src_dict)
        activation = ProjectReleaseActivation.from_dict(d.pop("activation"))

        before = InsightTrendPeriodSeries.from_dict(d.pop("before"))

        after = InsightTrendPeriodSeries.from_dict(d.pop("after"))

        insight_trend_release_comparison = cls(
            activation=activation,
            before=before,
            after=after,
        )

        insight_trend_release_comparison.additional_properties = d
        return insight_trend_release_comparison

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
