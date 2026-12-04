from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.scheduled_cache_staging_state import ScheduledCacheStagingState, check_scheduled_cache_staging_state
from ..types import UNSET, Unset

T = TypeVar("T", bound="ScheduledCacheStaging")


@_attrs_define
class ScheduledCacheStaging:
    """Private cache preparation and serving gateway readiness for a pending release."""

    state: ScheduledCacheStagingState
    ready_gateways: int
    serving_gateways: int
    fresh_until: datetime.datetime | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        state: str = self.state

        ready_gateways = self.ready_gateways

        serving_gateways = self.serving_gateways

        fresh_until: str | Unset = UNSET
        if not isinstance(self.fresh_until, Unset):
            fresh_until = self.fresh_until.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "state": state,
                "ready_gateways": ready_gateways,
                "serving_gateways": serving_gateways,
            }
        )
        if fresh_until is not UNSET:
            field_dict["fresh_until"] = fresh_until

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        state = check_scheduled_cache_staging_state(d.pop("state"))

        ready_gateways = d.pop("ready_gateways")

        serving_gateways = d.pop("serving_gateways")

        _fresh_until = d.pop("fresh_until", UNSET)
        fresh_until: datetime.datetime | Unset
        if isinstance(_fresh_until, Unset):
            fresh_until = UNSET
        else:
            fresh_until = datetime.datetime.fromisoformat(_fresh_until)

        scheduled_cache_staging = cls(
            state=state,
            ready_gateways=ready_gateways,
            serving_gateways=serving_gateways,
            fresh_until=fresh_until,
        )

        scheduled_cache_staging.additional_properties = d
        return scheduled_cache_staging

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
