from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="CacheRefreshImpactWindow")


@_attrs_define
class CacheRefreshImpactWindow:
    """Request and wake counts for one complete comparison window."""

    from_: datetime.datetime
    until: datetime.datetime
    eligible_gets: int
    refresh_wakes: int
    """Wakes caused by background cache refresh."""
    request_wakes: int
    """Wakes admitted by eligible GET requests."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        from_ = self.from_.isoformat()

        until = self.until.isoformat()

        eligible_gets = self.eligible_gets

        refresh_wakes = self.refresh_wakes

        request_wakes = self.request_wakes

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "from": from_,
                "until": until,
                "eligible_gets": eligible_gets,
                "refresh_wakes": refresh_wakes,
                "request_wakes": request_wakes,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        from_ = datetime.datetime.fromisoformat(d.pop("from"))

        until = datetime.datetime.fromisoformat(d.pop("until"))

        eligible_gets = d.pop("eligible_gets")

        refresh_wakes = d.pop("refresh_wakes")

        request_wakes = d.pop("request_wakes")

        cache_refresh_impact_window = cls(
            from_=from_,
            until=until,
            eligible_gets=eligible_gets,
            refresh_wakes=refresh_wakes,
            request_wakes=request_wakes,
        )

        cache_refresh_impact_window.additional_properties = d
        return cache_refresh_impact_window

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
