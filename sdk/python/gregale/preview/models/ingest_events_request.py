from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define

if TYPE_CHECKING:
    from ..models.ingest_event import IngestEvent


T = TypeVar("T", bound="IngestEventsRequest")


@_attrs_define
class IngestEventsRequest:
    """A batch of events sent with an ingest key."""

    events: list[IngestEvent]

    def to_dict(self) -> dict[str, Any]:
        events = []
        for events_item_data in self.events:
            events_item = events_item_data.to_dict()
            events.append(events_item)

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "events": events,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.ingest_event import IngestEvent

        d = dict(src_dict)
        events = []
        _events = d.pop("events")
        for events_item_data in _events:
            events_item = IngestEvent.from_dict(events_item_data)

            events.append(events_item)

        ingest_events_request = cls(
            events=events,
        )

        return ingest_events_request
