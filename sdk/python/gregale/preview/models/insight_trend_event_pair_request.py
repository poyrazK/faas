from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define

from ..models.insight_trend_event_pair_request_interval import (
    InsightTrendEventPairRequestInterval,
    check_insight_trend_event_pair_request_interval,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.insight_trend_event_pair_request_where import InsightTrendEventPairRequestWhere


T = TypeVar("T", bound="InsightTrendEventPairRequest")


@_attrs_define
class InsightTrendEventPairRequest:
    """Two distinct events with a shared date range, UTC interval and optional live cohort."""

    event: str
    """First event and numerator in ratio reports."""
    comparison_event: str
    """Second event and denominator in ratio reports."""
    where: InsightTrendEventPairRequestWhere | Unset = UNSET
    """Exact string matches on event properties. Every key must match on each compared series (in
    InsightTrendEventPairRequest)."""
    interval: InsightTrendEventPairRequestInterval | Unset = "day"
    cohort: str | Unset = UNSET
    """A single live cohort applied to both event series."""
    from_: datetime.datetime | Unset = UNSET
    until: datetime.datetime | Unset = UNSET

    def to_dict(self) -> dict[str, Any]:
        event = self.event

        comparison_event = self.comparison_event

        where: dict[str, Any] | Unset = UNSET
        if not isinstance(self.where, Unset):
            where = self.where.to_dict()

        interval: str | Unset = UNSET
        if not isinstance(self.interval, Unset):
            interval = self.interval

        cohort = self.cohort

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
                "comparison_event": comparison_event,
            }
        )
        if where is not UNSET:
            field_dict["where"] = where
        if interval is not UNSET:
            field_dict["interval"] = interval
        if cohort is not UNSET:
            field_dict["cohort"] = cohort
        if from_ is not UNSET:
            field_dict["from"] = from_
        if until is not UNSET:
            field_dict["until"] = until

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.insight_trend_event_pair_request_where import InsightTrendEventPairRequestWhere

        d = dict(src_dict)
        event = d.pop("event")

        comparison_event = d.pop("comparison_event")

        _where = d.pop("where", UNSET)
        where: InsightTrendEventPairRequestWhere | Unset
        if isinstance(_where, Unset):
            where = UNSET
        else:
            where = InsightTrendEventPairRequestWhere.from_dict(_where)

        _interval = d.pop("interval", UNSET)
        interval: InsightTrendEventPairRequestInterval | Unset
        if isinstance(_interval, Unset):
            interval = UNSET
        else:
            interval = check_insight_trend_event_pair_request_interval(_interval)

        cohort = d.pop("cohort", UNSET)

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

        insight_trend_event_pair_request = cls(
            event=event,
            comparison_event=comparison_event,
            where=where,
            interval=interval,
            cohort=cohort,
            from_=from_,
            until=until,
        )

        return insight_trend_event_pair_request
