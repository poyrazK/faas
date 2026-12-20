from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define

from ..models.insight_trend_period_request_interval import (
    InsightTrendPeriodRequestInterval,
    check_insight_trend_period_request_interval,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.insight_trend_period_request_where import InsightTrendPeriodRequestWhere


T = TypeVar("T", bound="InsightTrendPeriodRequest")


@_attrs_define
class InsightTrendPeriodRequest:
    """A trend over the most recent complete UTC buckets and the equally long window immediately before them."""

    event: str
    range_days: int
    """Requested lookback for each window."""
    where: InsightTrendPeriodRequestWhere | Unset = UNSET
    """Exact string matches on event properties. Every key must match on each compared series."""
    comparison_event: str | Unset = UNSET
    cohort: str | Unset = UNSET
    interval: InsightTrendPeriodRequestInterval | Unset = "day"

    def to_dict(self) -> dict[str, Any]:
        event = self.event

        range_days = self.range_days

        where: dict[str, Any] | Unset = UNSET
        if not isinstance(self.where, Unset):
            where = self.where.to_dict()

        comparison_event = self.comparison_event

        cohort = self.cohort

        interval: str | Unset = UNSET
        if not isinstance(self.interval, Unset):
            interval = self.interval

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "event": event,
                "range_days": range_days,
            }
        )
        if where is not UNSET:
            field_dict["where"] = where
        if comparison_event is not UNSET:
            field_dict["comparison_event"] = comparison_event
        if cohort is not UNSET:
            field_dict["cohort"] = cohort
        if interval is not UNSET:
            field_dict["interval"] = interval

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.insight_trend_period_request_where import InsightTrendPeriodRequestWhere

        d = dict(src_dict)
        event = d.pop("event")

        range_days = d.pop("range_days")

        _where = d.pop("where", UNSET)
        where: InsightTrendPeriodRequestWhere | Unset
        if isinstance(_where, Unset):
            where = UNSET
        else:
            where = InsightTrendPeriodRequestWhere.from_dict(_where)

        comparison_event = d.pop("comparison_event", UNSET)

        cohort = d.pop("cohort", UNSET)

        _interval = d.pop("interval", UNSET)
        interval: InsightTrendPeriodRequestInterval | Unset
        if isinstance(_interval, Unset):
            interval = UNSET
        else:
            interval = check_insight_trend_period_request_interval(_interval)

        insight_trend_period_request = cls(
            event=event,
            range_days=range_days,
            where=where,
            comparison_event=comparison_event,
            cohort=cohort,
            interval=interval,
        )

        return insight_trend_period_request
