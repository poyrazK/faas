from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.analytics_identify import AnalyticsIdentify
    from ..models.flag_event import FlagEvent
    from ..models.flag_exposure import FlagExposure


T = TypeVar("T", bound="FlagEventsRequest")


@_attrs_define
class FlagEventsRequest:
    """A batch of runtime conversion events."""

    events: list[FlagEvent] | Unset = UNSET
    """1 to 100 events, or none when the batch carries only exposures or identities."""
    exposures: list[FlagExposure] | Unset = UNSET
    identities: list[AnalyticsIdentify] | Unset = UNSET
    """Identities an app reports for its signed-in users, linking each anonymous identifier to a user for product
    analytics."""

    def to_dict(self) -> dict[str, Any]:
        events: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.events, Unset):
            events = []
            for events_item_data in self.events:
                events_item = events_item_data.to_dict()
                events.append(events_item)

        exposures: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.exposures, Unset):
            exposures = []
            for exposures_item_data in self.exposures:
                exposures_item = exposures_item_data.to_dict()
                exposures.append(exposures_item)

        identities: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.identities, Unset):
            identities = []
            for identities_item_data in self.identities:
                identities_item = identities_item_data.to_dict()
                identities.append(identities_item)

        field_dict: dict[str, Any] = {}

        field_dict.update({})
        if events is not UNSET:
            field_dict["events"] = events
        if exposures is not UNSET:
            field_dict["exposures"] = exposures
        if identities is not UNSET:
            field_dict["identities"] = identities

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.analytics_identify import AnalyticsIdentify
        from ..models.flag_event import FlagEvent
        from ..models.flag_exposure import FlagExposure

        d = dict(src_dict)
        _events = d.pop("events", UNSET)
        events: list[FlagEvent] | Unset = UNSET
        if _events is not UNSET:
            events = []
            for events_item_data in _events:
                events_item = FlagEvent.from_dict(events_item_data)

                events.append(events_item)

        _exposures = d.pop("exposures", UNSET)
        exposures: list[FlagExposure] | Unset = UNSET
        if _exposures is not UNSET:
            exposures = []
            for exposures_item_data in _exposures:
                exposures_item = FlagExposure.from_dict(exposures_item_data)

                exposures.append(exposures_item)

        _identities = d.pop("identities", UNSET)
        identities: list[AnalyticsIdentify] | Unset = UNSET
        if _identities is not UNSET:
            identities = []
            for identities_item_data in _identities:
                identities_item = AnalyticsIdentify.from_dict(identities_item_data)

                identities.append(identities_item)

        flag_events_request = cls(
            events=events,
            exposures=exposures,
            identities=identities,
        )

        return flag_events_request
