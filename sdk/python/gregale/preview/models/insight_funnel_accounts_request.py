from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.insight_funnel_accounts_request_outcome import (
    InsightFunnelAccountsRequestOutcome,
    check_insight_funnel_accounts_request_outcome,
)
from ..models.insight_funnel_accounts_request_sort import (
    InsightFunnelAccountsRequestSort,
    check_insight_funnel_accounts_request_sort,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.insight_funnel_request import InsightFunnelRequest
    from ..models.insight_funnel_segment_filter import InsightFunnelSegmentFilter


T = TypeVar("T", bound="InsightFunnelAccountsRequest")


@_attrs_define
class InsightFunnelAccountsRequest:
    """Insight funnel accounts request."""

    funnel: InsightFunnelRequest
    """A funnel query."""
    step: int
    """One-based funnel step."""
    outcome: InsightFunnelAccountsRequestOutcome
    cohort_refreshed_at: datetime.datetime | Unset = UNSET
    """Membership timestamp from the selected cohort in the report."""
    full_conversion_window: bool | Unset = UNSET
    """Use the full conversion deadline for each entrant from a period comparison. Send the unchanged from and
    until from that period."""
    segment: InsightFunnelSegmentFilter | Unset = UNSET
    """Selects the returned segment using the same property on the matched funnel entry event."""
    sort: InsightFunnelAccountsRequestSort | Unset = UNSET
    """Sort reached accounts at step 2 or later by descending time from the preceding step. Omit to use account ID
    order."""
    after: str | Unset = UNSET
    """Opaque cursor from the preceding page of the same query and sort."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        funnel = self.funnel.to_dict()

        step = self.step

        outcome: str = self.outcome

        cohort_refreshed_at: str | Unset = UNSET
        if not isinstance(self.cohort_refreshed_at, Unset):
            cohort_refreshed_at = self.cohort_refreshed_at.isoformat()

        full_conversion_window = self.full_conversion_window

        segment: dict[str, Any] | Unset = UNSET
        if not isinstance(self.segment, Unset):
            segment = self.segment.to_dict()

        sort: str | Unset = UNSET
        if not isinstance(self.sort, Unset):
            sort = self.sort

        after = self.after

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "funnel": funnel,
                "step": step,
                "outcome": outcome,
            }
        )
        if cohort_refreshed_at is not UNSET:
            field_dict["cohort_refreshed_at"] = cohort_refreshed_at
        if full_conversion_window is not UNSET:
            field_dict["full_conversion_window"] = full_conversion_window
        if segment is not UNSET:
            field_dict["segment"] = segment
        if sort is not UNSET:
            field_dict["sort"] = sort
        if after is not UNSET:
            field_dict["after"] = after

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.insight_funnel_request import InsightFunnelRequest
        from ..models.insight_funnel_segment_filter import InsightFunnelSegmentFilter

        d = dict(src_dict)
        funnel = InsightFunnelRequest.from_dict(d.pop("funnel"))

        step = d.pop("step")

        outcome = check_insight_funnel_accounts_request_outcome(d.pop("outcome"))

        _cohort_refreshed_at = d.pop("cohort_refreshed_at", UNSET)
        cohort_refreshed_at: datetime.datetime | Unset
        if isinstance(_cohort_refreshed_at, Unset):
            cohort_refreshed_at = UNSET
        else:
            cohort_refreshed_at = datetime.datetime.fromisoformat(_cohort_refreshed_at)

        full_conversion_window = d.pop("full_conversion_window", UNSET)

        _segment = d.pop("segment", UNSET)
        segment: InsightFunnelSegmentFilter | Unset
        if isinstance(_segment, Unset):
            segment = UNSET
        else:
            segment = InsightFunnelSegmentFilter.from_dict(_segment)

        _sort = d.pop("sort", UNSET)
        sort: InsightFunnelAccountsRequestSort | Unset
        if isinstance(_sort, Unset):
            sort = UNSET
        else:
            sort = check_insight_funnel_accounts_request_sort(_sort)

        after = d.pop("after", UNSET)

        insight_funnel_accounts_request = cls(
            funnel=funnel,
            step=step,
            outcome=outcome,
            cohort_refreshed_at=cohort_refreshed_at,
            full_conversion_window=full_conversion_window,
            segment=segment,
            sort=sort,
            after=after,
        )

        insight_funnel_accounts_request.additional_properties = d
        return insight_funnel_accounts_request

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
