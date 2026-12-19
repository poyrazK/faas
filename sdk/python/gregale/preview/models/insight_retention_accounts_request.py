from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.insight_retention_accounts_request_outcome import (
    InsightRetentionAccountsRequestOutcome,
    check_insight_retention_accounts_request_outcome,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.insight_retention_request import InsightRetentionRequest


T = TypeVar("T", bound="InsightRetentionAccountsRequest")


@_attrs_define
class InsightRetentionAccountsRequest:
    """Insight retention accounts request."""

    retention: InsightRetentionRequest
    """A retention query."""
    period: int
    """One-based return period."""
    outcome: InsightRetentionAccountsRequestOutcome
    as_of: datetime.datetime | Unset = UNSET
    """Optional cutoff for completed return periods from the report."""
    cohort_start: datetime.datetime | Unset = UNSET
    """UTC cohort start. Select either a cohort or a breakdown."""
    breakdown: str | Unset = UNSET
    """Value from the retention report's breakdown row."""
    cohort_refreshed_at: datetime.datetime | Unset = UNSET
    """Membership timestamp of the single live cohort selected for this cell."""
    after: UUID | Unset = UNSET
    """The next cursor from the preceding page of the same query."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        retention = self.retention.to_dict()

        period = self.period

        outcome: str = self.outcome

        as_of: str | Unset = UNSET
        if not isinstance(self.as_of, Unset):
            as_of = self.as_of.isoformat()

        cohort_start: str | Unset = UNSET
        if not isinstance(self.cohort_start, Unset):
            cohort_start = self.cohort_start.isoformat()

        breakdown = self.breakdown

        cohort_refreshed_at: str | Unset = UNSET
        if not isinstance(self.cohort_refreshed_at, Unset):
            cohort_refreshed_at = self.cohort_refreshed_at.isoformat()

        after: str | Unset = UNSET
        if not isinstance(self.after, Unset):
            after = str(self.after)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "retention": retention,
                "period": period,
                "outcome": outcome,
            }
        )
        if as_of is not UNSET:
            field_dict["as_of"] = as_of
        if cohort_start is not UNSET:
            field_dict["cohort_start"] = cohort_start
        if breakdown is not UNSET:
            field_dict["breakdown"] = breakdown
        if cohort_refreshed_at is not UNSET:
            field_dict["cohort_refreshed_at"] = cohort_refreshed_at
        if after is not UNSET:
            field_dict["after"] = after

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.insight_retention_request import InsightRetentionRequest

        d = dict(src_dict)
        retention = InsightRetentionRequest.from_dict(d.pop("retention"))

        period = d.pop("period")

        outcome = check_insight_retention_accounts_request_outcome(d.pop("outcome"))

        _as_of = d.pop("as_of", UNSET)
        as_of: datetime.datetime | Unset
        if isinstance(_as_of, Unset):
            as_of = UNSET
        else:
            as_of = datetime.datetime.fromisoformat(_as_of)

        _cohort_start = d.pop("cohort_start", UNSET)
        cohort_start: datetime.datetime | Unset
        if isinstance(_cohort_start, Unset):
            cohort_start = UNSET
        else:
            cohort_start = datetime.datetime.fromisoformat(_cohort_start)

        breakdown = d.pop("breakdown", UNSET)

        _cohort_refreshed_at = d.pop("cohort_refreshed_at", UNSET)
        cohort_refreshed_at: datetime.datetime | Unset
        if isinstance(_cohort_refreshed_at, Unset):
            cohort_refreshed_at = UNSET
        else:
            cohort_refreshed_at = datetime.datetime.fromisoformat(_cohort_refreshed_at)

        _after = d.pop("after", UNSET)
        after: UUID | Unset
        if isinstance(_after, Unset):
            after = UNSET
        else:
            after = UUID(_after)

        insight_retention_accounts_request = cls(
            retention=retention,
            period=period,
            outcome=outcome,
            as_of=as_of,
            cohort_start=cohort_start,
            breakdown=breakdown,
            cohort_refreshed_at=cohort_refreshed_at,
            after=after,
        )

        insight_retention_accounts_request.additional_properties = d
        return insight_retention_accounts_request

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
