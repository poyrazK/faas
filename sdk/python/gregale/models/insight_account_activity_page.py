from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.insight_account_activity_event import InsightAccountActivityEvent


T = TypeVar("T", bound="InsightAccountActivityPage")


@_attrs_define
class InsightAccountActivityPage:
    """Insight account activity page."""

    from_: datetime.datetime
    """Inclusive start of the available activity window."""
    until: datetime.datetime
    """Exclusive end of the available activity window."""
    events: list[InsightAccountActivityEvent]
    next_cursor: str | Unset = UNSET
    """Cursor for the next older page in the same query."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        from_ = self.from_.isoformat()

        until = self.until.isoformat()

        events = []
        for events_item_data in self.events:
            events_item = events_item_data.to_dict()
            events.append(events_item)

        next_cursor = self.next_cursor

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "from": from_,
                "until": until,
                "events": events,
            }
        )
        if next_cursor is not UNSET:
            field_dict["next_cursor"] = next_cursor

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.insight_account_activity_event import InsightAccountActivityEvent

        d = dict(src_dict)
        from_ = datetime.datetime.fromisoformat(d.pop("from"))

        until = datetime.datetime.fromisoformat(d.pop("until"))

        events = []
        _events = d.pop("events")
        for events_item_data in _events:
            events_item = InsightAccountActivityEvent.from_dict(events_item_data)

            events.append(events_item)

        next_cursor = d.pop("next_cursor", UNSET)

        insight_account_activity_page = cls(
            from_=from_,
            until=until,
            events=events,
            next_cursor=next_cursor,
        )

        insight_account_activity_page.additional_properties = d
        return insight_account_activity_page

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
