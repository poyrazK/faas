from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.insight_trend_release_request_where import InsightTrendReleaseRequestWhere


T = TypeVar("T", bound="InsightTrendReleaseRequest")


@_attrs_define
class InsightTrendReleaseRequest:
    """Insight trend release request."""

    activation: UUID
    """ID of the recorded project release activation."""
    event: str
    comparison_event: str | Unset = UNSET
    cohort: str | Unset = UNSET
    comparison_cohort: str | Unset = UNSET
    where: InsightTrendReleaseRequestWhere | Unset = UNSET
    """Exact matches applied to both windows and all series."""

    def to_dict(self) -> dict[str, Any]:
        activation = str(self.activation)

        event = self.event

        comparison_event = self.comparison_event

        cohort = self.cohort

        comparison_cohort = self.comparison_cohort

        where: dict[str, Any] | Unset = UNSET
        if not isinstance(self.where, Unset):
            where = self.where.to_dict()

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "activation": activation,
                "event": event,
            }
        )
        if comparison_event is not UNSET:
            field_dict["comparison_event"] = comparison_event
        if cohort is not UNSET:
            field_dict["cohort"] = cohort
        if comparison_cohort is not UNSET:
            field_dict["comparison_cohort"] = comparison_cohort
        if where is not UNSET:
            field_dict["where"] = where

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.insight_trend_release_request_where import InsightTrendReleaseRequestWhere

        d = dict(src_dict)
        activation = UUID(d.pop("activation"))

        event = d.pop("event")

        comparison_event = d.pop("comparison_event", UNSET)

        cohort = d.pop("cohort", UNSET)

        comparison_cohort = d.pop("comparison_cohort", UNSET)

        _where = d.pop("where", UNSET)
        where: InsightTrendReleaseRequestWhere | Unset
        if isinstance(_where, Unset):
            where = UNSET
        else:
            where = InsightTrendReleaseRequestWhere.from_dict(_where)

        insight_trend_release_request = cls(
            activation=activation,
            event=event,
            comparison_event=comparison_event,
            cohort=cohort,
            comparison_cohort=comparison_cohort,
            where=where,
        )

        return insight_trend_release_request
