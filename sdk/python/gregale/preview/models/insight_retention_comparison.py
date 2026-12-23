from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.insight_retention_comparison_period import (
    InsightRetentionComparisonPeriod,
    check_insight_retention_comparison_period,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.insight_retention_row import InsightRetentionRow
    from ..models.insight_trend_cohort import InsightTrendCohort


T = TypeVar("T", bound="InsightRetentionComparison")


@_attrs_define
class InsightRetentionComparison:
    """Insight retention comparison."""

    from_: datetime.datetime
    until: datetime.datetime
    as_of: datetime.datetime
    """Shared cutoff for completed return periods."""
    period: InsightRetentionComparisonPeriod
    periods: int
    primary: InsightRetentionRow
    """A retention cohort, breakdown value or the overall row."""
    baseline: InsightRetentionRow
    """A retention cohort, breakdown value or the overall row."""
    truncated: bool
    """Either cohort or query reached its account limit."""
    primary_cohort: InsightTrendCohort | Unset = UNSET
    """Materialized live cohort membership used by the report."""
    baseline_cohort: InsightTrendCohort | Unset = UNSET
    """Materialized live cohort membership used by the report."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        from_ = self.from_.isoformat()

        until = self.until.isoformat()

        as_of = self.as_of.isoformat()

        period: str = self.period

        periods = self.periods

        primary = self.primary.to_dict()

        baseline = self.baseline.to_dict()

        truncated = self.truncated

        primary_cohort: dict[str, Any] | Unset = UNSET
        if not isinstance(self.primary_cohort, Unset):
            primary_cohort = self.primary_cohort.to_dict()

        baseline_cohort: dict[str, Any] | Unset = UNSET
        if not isinstance(self.baseline_cohort, Unset):
            baseline_cohort = self.baseline_cohort.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "from": from_,
                "until": until,
                "as_of": as_of,
                "period": period,
                "periods": periods,
                "primary": primary,
                "baseline": baseline,
                "truncated": truncated,
            }
        )
        if primary_cohort is not UNSET:
            field_dict["primary_cohort"] = primary_cohort
        if baseline_cohort is not UNSET:
            field_dict["baseline_cohort"] = baseline_cohort

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.insight_retention_row import InsightRetentionRow
        from ..models.insight_trend_cohort import InsightTrendCohort

        d = dict(src_dict)
        from_ = datetime.datetime.fromisoformat(d.pop("from"))

        until = datetime.datetime.fromisoformat(d.pop("until"))

        as_of = datetime.datetime.fromisoformat(d.pop("as_of"))

        period = check_insight_retention_comparison_period(d.pop("period"))

        periods = d.pop("periods")

        primary = InsightRetentionRow.from_dict(d.pop("primary"))

        baseline = InsightRetentionRow.from_dict(d.pop("baseline"))

        truncated = d.pop("truncated")

        _primary_cohort = d.pop("primary_cohort", UNSET)
        primary_cohort: InsightTrendCohort | Unset
        if isinstance(_primary_cohort, Unset):
            primary_cohort = UNSET
        else:
            primary_cohort = InsightTrendCohort.from_dict(_primary_cohort)

        _baseline_cohort = d.pop("baseline_cohort", UNSET)
        baseline_cohort: InsightTrendCohort | Unset
        if isinstance(_baseline_cohort, Unset):
            baseline_cohort = UNSET
        else:
            baseline_cohort = InsightTrendCohort.from_dict(_baseline_cohort)

        insight_retention_comparison = cls(
            from_=from_,
            until=until,
            as_of=as_of,
            period=period,
            periods=periods,
            primary=primary,
            baseline=baseline,
            truncated=truncated,
            primary_cohort=primary_cohort,
            baseline_cohort=baseline_cohort,
        )

        insight_retention_comparison.additional_properties = d
        return insight_retention_comparison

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
