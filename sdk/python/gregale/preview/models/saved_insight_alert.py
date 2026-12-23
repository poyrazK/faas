from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define

from ..models.saved_insight_alert_comparison import SavedInsightAlertComparison, check_saved_insight_alert_comparison
from ..types import UNSET, Unset

T = TypeVar("T", bound="SavedInsightAlert")


@_attrs_define
class SavedInsightAlert:
    """Checks a saved insight against a fixed threshold or compares completed periods for funnel conversion or retention."""

    comparison: SavedInsightAlertComparison
    threshold: float
    """Event-ratio, funnel and retention values are fractions. Drop thresholds are positive fractions at most 1,
    for example 0.05 for a five percentage point drop."""
    min_entrants: int | Unset = UNSET
    """Required for drop alerts. Minimum entrants per funnel window or eligible units per retention cohort."""
    segment_property: str | Unset = UNSET
    """Optional entry event property for segment comparisons captured by funnel and retention drop alerts."""

    def to_dict(self) -> dict[str, Any]:
        comparison: str = self.comparison

        threshold = self.threshold

        min_entrants = self.min_entrants

        segment_property = self.segment_property

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "comparison": comparison,
                "threshold": threshold,
            }
        )
        if min_entrants is not UNSET:
            field_dict["min_entrants"] = min_entrants
        if segment_property is not UNSET:
            field_dict["segment_property"] = segment_property

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        comparison = check_saved_insight_alert_comparison(d.pop("comparison"))

        threshold = d.pop("threshold")

        min_entrants = d.pop("min_entrants", UNSET)

        segment_property = d.pop("segment_property", UNSET)

        saved_insight_alert = cls(
            comparison=comparison,
            threshold=threshold,
            min_entrants=min_entrants,
            segment_property=segment_property,
        )

        return saved_insight_alert
