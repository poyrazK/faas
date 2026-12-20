from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.analytics_identify import AnalyticsIdentify
    from ..models.ingest_event import IngestEvent


T = TypeVar("T", bound="IngestEventsRequest")


@_attrs_define
class IngestEventsRequest:
    """A batch of events sent with an ingest key."""

    events: list[IngestEvent]
    """1 to 100 events, or none when the batch carries only identities."""
    identities: list[AnalyticsIdentify] | Unset = UNSET
    """Links of anonymous identifiers to users. Product analytics then counts each anonymous identifier's events as
    its user's."""

    def to_dict(self) -> dict[str, Any]:
        events = []
        for events_item_data in self.events:
            events_item = events_item_data.to_dict()
            events.append(events_item)

        identities: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.identities, Unset):
            identities = []
            for identities_item_data in self.identities:
                identities_item = identities_item_data.to_dict()
                identities.append(identities_item)

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "events": events,
            }
        )
        if identities is not UNSET:
            field_dict["identities"] = identities

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.analytics_identify import AnalyticsIdentify
        from ..models.ingest_event import IngestEvent

        d = dict(src_dict)
        events = []
        _events = d.pop("events")
        for events_item_data in _events:
            events_item = IngestEvent.from_dict(events_item_data)

            events.append(events_item)

        _identities = d.pop("identities", UNSET)
        identities: list[AnalyticsIdentify] | Unset = UNSET
        if _identities is not UNSET:
            identities = []
            for identities_item_data in _identities:
                identities_item = AnalyticsIdentify.from_dict(identities_item_data)

                identities.append(identities_item)

        ingest_events_request = cls(
            events=events,
            identities=identities,
        )

        return ingest_events_request
