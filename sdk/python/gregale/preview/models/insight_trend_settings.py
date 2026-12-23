from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define

from ..models.insight_trend_settings_metric import InsightTrendSettingsMetric, check_insight_trend_settings_metric
from ..types import UNSET, Unset

T = TypeVar("T", bound="InsightTrendSettings")


@_attrs_define
class InsightTrendSettings:
    """Display settings for a saved account trend with UTC calendar buckets."""

    metric: InsightTrendSettingsMetric
    """Total events, unique accounts, percentage of current cohort members by bucket, or the first event count
    divided by the second by bucket."""
    property_: str | Unset = UNSET
    values: list[str] | Unset = UNSET
    """Literal values to plot for the property."""
    cohort: str | Unset = UNSET
    """Live cohort key in the report environment."""
    comparison_cohort: str | Unset = UNSET
    """A distinct live cohort to compare using units or cohort_percent."""
    comparison_event: str | Unset = UNSET
    """A second event to chart or use as the denominator of an event ratio."""
    compare_previous_period: bool | Unset = UNSET
    """Compare the two last equal windows of complete UTC buckets for one population."""

    def to_dict(self) -> dict[str, Any]:
        metric: str = self.metric

        property_ = self.property_

        values: list[str] | Unset = UNSET
        if not isinstance(self.values, Unset):
            values = self.values

        cohort = self.cohort

        comparison_cohort = self.comparison_cohort

        comparison_event = self.comparison_event

        compare_previous_period = self.compare_previous_period

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "metric": metric,
            }
        )
        if property_ is not UNSET:
            field_dict["property"] = property_
        if values is not UNSET:
            field_dict["values"] = values
        if cohort is not UNSET:
            field_dict["cohort"] = cohort
        if comparison_cohort is not UNSET:
            field_dict["comparison_cohort"] = comparison_cohort
        if comparison_event is not UNSET:
            field_dict["comparison_event"] = comparison_event
        if compare_previous_period is not UNSET:
            field_dict["compare_previous_period"] = compare_previous_period

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        metric = check_insight_trend_settings_metric(d.pop("metric"))

        property_ = d.pop("property", UNSET)

        values = cast(list[str], d.pop("values", UNSET))

        cohort = d.pop("cohort", UNSET)

        comparison_cohort = d.pop("comparison_cohort", UNSET)

        comparison_event = d.pop("comparison_event", UNSET)

        compare_previous_period = d.pop("compare_previous_period", UNSET)

        insight_trend_settings = cls(
            metric=metric,
            property_=property_,
            values=values,
            cohort=cohort,
            comparison_cohort=comparison_cohort,
            comparison_event=comparison_event,
            compare_previous_period=compare_previous_period,
        )

        return insight_trend_settings
