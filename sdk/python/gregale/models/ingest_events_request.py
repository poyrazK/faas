from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.analytics_identify import AnalyticsIdentify
    from ..models.analytics_profile_set import AnalyticsProfileSet
    from ..models.ingest_event import IngestEvent


T = TypeVar("T", bound="IngestEventsRequest")


@_attrs_define
class IngestEventsRequest:
    """A batch of events sent with an ingest key."""

    events: list[IngestEvent]
    """1 to 100 events, or none when the batch carries only identities or profiles."""
    sent_at: datetime.datetime | Unset = UNSET
    """The sender's clock when it sent this batch. When it is more than a minute off, the events' `at` times are
    corrected by the difference, so a device with a wrong clock does not lose its events."""
    identities: list[AnalyticsIdentify] | Unset = UNSET
    """Links of anonymous identifiers to users. Product analytics then counts each anonymous identifier's events as
    its user's."""
    profiles: list[AnalyticsProfileSet] | Unset = UNSET
    """Changes to users' profiles, applied after the batch's identities. A browser key changes only profiles that
    exist: of the subject or of the user it links to."""

    def to_dict(self) -> dict[str, Any]:
        events = []
        for events_item_data in self.events:
            events_item = events_item_data.to_dict()
            events.append(events_item)

        sent_at: str | Unset = UNSET
        if not isinstance(self.sent_at, Unset):
            sent_at = self.sent_at.isoformat()

        identities: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.identities, Unset):
            identities = []
            for identities_item_data in self.identities:
                identities_item = identities_item_data.to_dict()
                identities.append(identities_item)

        profiles: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.profiles, Unset):
            profiles = []
            for profiles_item_data in self.profiles:
                profiles_item = profiles_item_data.to_dict()
                profiles.append(profiles_item)

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "events": events,
            }
        )
        if sent_at is not UNSET:
            field_dict["sent_at"] = sent_at
        if identities is not UNSET:
            field_dict["identities"] = identities
        if profiles is not UNSET:
            field_dict["profiles"] = profiles

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.analytics_identify import AnalyticsIdentify
        from ..models.analytics_profile_set import AnalyticsProfileSet
        from ..models.ingest_event import IngestEvent

        d = dict(src_dict)
        events = []
        _events = d.pop("events")
        for events_item_data in _events:
            events_item = IngestEvent.from_dict(events_item_data)

            events.append(events_item)

        _sent_at = d.pop("sent_at", UNSET)
        sent_at: datetime.datetime | Unset
        if isinstance(_sent_at, Unset):
            sent_at = UNSET
        else:
            sent_at = datetime.datetime.fromisoformat(_sent_at)

        _identities = d.pop("identities", UNSET)
        identities: list[AnalyticsIdentify] | Unset = UNSET
        if _identities is not UNSET:
            identities = []
            for identities_item_data in _identities:
                identities_item = AnalyticsIdentify.from_dict(identities_item_data)

                identities.append(identities_item)

        _profiles = d.pop("profiles", UNSET)
        profiles: list[AnalyticsProfileSet] | Unset = UNSET
        if _profiles is not UNSET:
            profiles = []
            for profiles_item_data in _profiles:
                profiles_item = AnalyticsProfileSet.from_dict(profiles_item_data)

                profiles.append(profiles_item)

        ingest_events_request = cls(
            events=events,
            sent_at=sent_at,
            identities=identities,
            profiles=profiles,
        )

        return ingest_events_request
