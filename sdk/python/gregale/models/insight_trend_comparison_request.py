from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define

from ..models.insight_trend_comparison_request_interval import (
    InsightTrendComparisonRequestInterval,
    check_insight_trend_comparison_request_interval,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.insight_trend_comparison_request_where import InsightTrendComparisonRequestWhere


T = TypeVar("T", bound="InsightTrendComparisonRequest")


@_attrs_define
class InsightTrendComparisonRequest:
    """Insight trend comparison request."""

    event: str
    cohort: str
    comparison_cohort: str
    where: InsightTrendComparisonRequestWhere | Unset = UNSET
    """Exact string matches on event properties. Every key must match on each compared series (in
    InsightTrendComparisonRequest)."""
    interval: InsightTrendComparisonRequestInterval | Unset = "day"
    from_: datetime.datetime | Unset = UNSET
    until: datetime.datetime | Unset = UNSET

    def to_dict(self) -> dict[str, Any]:
        event = self.event

        cohort = self.cohort

        comparison_cohort = self.comparison_cohort

        where: dict[str, Any] | Unset = UNSET
        if not isinstance(self.where, Unset):
            where = self.where.to_dict()

        interval: str | Unset = UNSET
        if not isinstance(self.interval, Unset):
            interval = self.interval

        from_: str | Unset = UNSET
        if not isinstance(self.from_, Unset):
            from_ = self.from_.isoformat()

        until: str | Unset = UNSET
        if not isinstance(self.until, Unset):
            until = self.until.isoformat()

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "event": event,
                "cohort": cohort,
                "comparison_cohort": comparison_cohort,
            }
        )
        if where is not UNSET:
            field_dict["where"] = where
        if interval is not UNSET:
            field_dict["interval"] = interval
        if from_ is not UNSET:
            field_dict["from"] = from_
        if until is not UNSET:
            field_dict["until"] = until

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.insight_trend_comparison_request_where import InsightTrendComparisonRequestWhere

        d = dict(src_dict)
        event = d.pop("event")

        cohort = d.pop("cohort")

        comparison_cohort = d.pop("comparison_cohort")

        _where = d.pop("where", UNSET)
        where: InsightTrendComparisonRequestWhere | Unset
        if isinstance(_where, Unset):
            where = UNSET
        else:
            where = InsightTrendComparisonRequestWhere.from_dict(_where)

        _interval = d.pop("interval", UNSET)
        interval: InsightTrendComparisonRequestInterval | Unset
        if isinstance(_interval, Unset):
            interval = UNSET
        else:
            interval = check_insight_trend_comparison_request_interval(_interval)

        _from_ = d.pop("from", UNSET)
        from_: datetime.datetime | Unset
        if isinstance(_from_, Unset):
            from_ = UNSET
        else:
            from_ = datetime.datetime.fromisoformat(_from_)

        _until = d.pop("until", UNSET)
        until: datetime.datetime | Unset
        if isinstance(_until, Unset):
            until = UNSET
        else:
            until = datetime.datetime.fromisoformat(_until)

        insight_trend_comparison_request = cls(
            event=event,
            cohort=cohort,
            comparison_cohort=comparison_cohort,
            where=where,
            interval=interval,
            from_=from_,
            until=until,
        )

        return insight_trend_comparison_request
