from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.analytics_identities_result import AnalyticsIdentitiesResult
    from ..models.analytics_profiles_result import AnalyticsProfilesResult
    from ..models.flag_events_response_dropped import FlagEventsResponseDropped
    from ..models.flag_events_response_month import FlagEventsResponseMonth


T = TypeVar("T", bound="FlagEventsResponse")


@_attrs_define
class FlagEventsResponse:
    """Accepted and dropped events of a batch, and the month's event usage except to a browser key."""

    accepted: int
    dropped: FlagEventsResponseDropped
    exposures: int | Unset = UNSET
    """Exposures that matched a running subject experiment of an active customer."""
    identities: AnalyticsIdentitiesResult | Unset = UNSET
    """A batch's identities by outcome."""
    profiles: AnalyticsProfilesResult | Unset = UNSET
    """A batch's profile changes by outcome."""
    month: FlagEventsResponseMonth | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        accepted = self.accepted

        dropped = self.dropped.to_dict()

        exposures = self.exposures

        identities: dict[str, Any] | Unset = UNSET
        if not isinstance(self.identities, Unset):
            identities = self.identities.to_dict()

        profiles: dict[str, Any] | Unset = UNSET
        if not isinstance(self.profiles, Unset):
            profiles = self.profiles.to_dict()

        month: dict[str, Any] | Unset = UNSET
        if not isinstance(self.month, Unset):
            month = self.month.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "accepted": accepted,
                "dropped": dropped,
            }
        )
        if exposures is not UNSET:
            field_dict["exposures"] = exposures
        if identities is not UNSET:
            field_dict["identities"] = identities
        if profiles is not UNSET:
            field_dict["profiles"] = profiles
        if month is not UNSET:
            field_dict["month"] = month

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.analytics_identities_result import AnalyticsIdentitiesResult
        from ..models.analytics_profiles_result import AnalyticsProfilesResult
        from ..models.flag_events_response_dropped import FlagEventsResponseDropped
        from ..models.flag_events_response_month import FlagEventsResponseMonth

        d = dict(src_dict)
        accepted = d.pop("accepted")

        dropped = FlagEventsResponseDropped.from_dict(d.pop("dropped"))

        exposures = d.pop("exposures", UNSET)

        _identities = d.pop("identities", UNSET)
        identities: AnalyticsIdentitiesResult | Unset
        if isinstance(_identities, Unset):
            identities = UNSET
        else:
            identities = AnalyticsIdentitiesResult.from_dict(_identities)

        _profiles = d.pop("profiles", UNSET)
        profiles: AnalyticsProfilesResult | Unset
        if isinstance(_profiles, Unset):
            profiles = UNSET
        else:
            profiles = AnalyticsProfilesResult.from_dict(_profiles)

        _month = d.pop("month", UNSET)
        month: FlagEventsResponseMonth | Unset
        if isinstance(_month, Unset):
            month = UNSET
        else:
            month = FlagEventsResponseMonth.from_dict(_month)

        flag_events_response = cls(
            accepted=accepted,
            dropped=dropped,
            exposures=exposures,
            identities=identities,
            profiles=profiles,
            month=month,
        )

        flag_events_response.additional_properties = d
        return flag_events_response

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
