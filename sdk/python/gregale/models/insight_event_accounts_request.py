from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.insight_event_accounts_request_where import InsightEventAccountsRequestWhere


T = TypeVar("T", bound="InsightEventAccountsRequest")


@_attrs_define
class InsightEventAccountsRequest:
    """Insight event accounts request."""

    event: str
    from_: datetime.datetime
    """Inclusive effective bucket start."""
    until: datetime.datetime
    """Exclusive effective bucket end."""
    where: InsightEventAccountsRequestWhere | Unset = UNSET
    """Exact event properties to match. An empty string matches an explicitly empty property value."""
    after: UUID | Unset = UNSET
    """Cursor from the previous page (in InsightEventAccountsRequest)."""
    cohort: str | Unset = UNSET
    """Live cohort key from the series."""
    cohort_refreshed_at: datetime.datetime | Unset = UNSET
    """Series membership refresh timestamp required for an exact drill-down across a cohort refresh."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        event = self.event

        from_ = self.from_.isoformat()

        until = self.until.isoformat()

        where: dict[str, Any] | Unset = UNSET
        if not isinstance(self.where, Unset):
            where = self.where.to_dict()

        after: str | Unset = UNSET
        if not isinstance(self.after, Unset):
            after = str(self.after)

        cohort = self.cohort

        cohort_refreshed_at: str | Unset = UNSET
        if not isinstance(self.cohort_refreshed_at, Unset):
            cohort_refreshed_at = self.cohort_refreshed_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "event": event,
                "from": from_,
                "until": until,
            }
        )
        if where is not UNSET:
            field_dict["where"] = where
        if after is not UNSET:
            field_dict["after"] = after
        if cohort is not UNSET:
            field_dict["cohort"] = cohort
        if cohort_refreshed_at is not UNSET:
            field_dict["cohort_refreshed_at"] = cohort_refreshed_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.insight_event_accounts_request_where import InsightEventAccountsRequestWhere

        d = dict(src_dict)
        event = d.pop("event")

        from_ = datetime.datetime.fromisoformat(d.pop("from"))

        until = datetime.datetime.fromisoformat(d.pop("until"))

        _where = d.pop("where", UNSET)
        where: InsightEventAccountsRequestWhere | Unset
        if isinstance(_where, Unset):
            where = UNSET
        else:
            where = InsightEventAccountsRequestWhere.from_dict(_where)

        _after = d.pop("after", UNSET)
        after: UUID | Unset
        if isinstance(_after, Unset):
            after = UNSET
        else:
            after = UUID(_after)

        cohort = d.pop("cohort", UNSET)

        _cohort_refreshed_at = d.pop("cohort_refreshed_at", UNSET)
        cohort_refreshed_at: datetime.datetime | Unset
        if isinstance(_cohort_refreshed_at, Unset):
            cohort_refreshed_at = UNSET
        else:
            cohort_refreshed_at = datetime.datetime.fromisoformat(_cohort_refreshed_at)

        insight_event_accounts_request = cls(
            event=event,
            from_=from_,
            until=until,
            where=where,
            after=after,
            cohort=cohort,
            cohort_refreshed_at=cohort_refreshed_at,
        )

        insight_event_accounts_request.additional_properties = d
        return insight_event_accounts_request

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
