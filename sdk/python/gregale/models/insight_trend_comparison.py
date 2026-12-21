from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define

if TYPE_CHECKING:
    from ..models.insight_event_series import InsightEventSeries


T = TypeVar("T", bound="InsightTrendComparison")


@_attrs_define
class InsightTrendComparison:
    """Insight trend comparison."""

    primary: InsightEventSeries
    """A product analytics event series."""
    comparison: InsightEventSeries
    """A product analytics event series."""

    def to_dict(self) -> dict[str, Any]:
        primary = self.primary.to_dict()

        comparison = self.comparison.to_dict()

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "primary": primary,
                "comparison": comparison,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.insight_event_series import InsightEventSeries

        d = dict(src_dict)
        primary = InsightEventSeries.from_dict(d.pop("primary"))

        comparison = InsightEventSeries.from_dict(d.pop("comparison"))

        insight_trend_comparison = cls(
            primary=primary,
            comparison=comparison,
        )

        return insight_trend_comparison
