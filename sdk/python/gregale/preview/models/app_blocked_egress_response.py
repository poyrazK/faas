from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.app_blocked_egress_destination import AppBlockedEgressDestination


T = TypeVar("T", bound="AppBlockedEgressResponse")


@_attrs_define
class AppBlockedEgressResponse:
    """Destinations an app tried to reach and the egress policy blocked."""

    app: str
    """Slug of the app whose blocked connections are listed."""
    since: datetime.datetime
    until: datetime.datetime
    destinations: list[AppBlockedEgressDestination]
    total: int
    """Number of blocked destinations in the window."""
    truncated: bool
    """More destinations were blocked than `destinations` holds; raise `limit` to see the rest."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app = self.app

        since = self.since.isoformat()

        until = self.until.isoformat()

        destinations = []
        for destinations_item_data in self.destinations:
            destinations_item = destinations_item_data.to_dict()
            destinations.append(destinations_item)

        total = self.total

        truncated = self.truncated

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app": app,
                "since": since,
                "until": until,
                "destinations": destinations,
                "total": total,
                "truncated": truncated,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.app_blocked_egress_destination import AppBlockedEgressDestination

        d = dict(src_dict)
        app = d.pop("app")

        since = datetime.datetime.fromisoformat(d.pop("since"))

        until = datetime.datetime.fromisoformat(d.pop("until"))

        destinations = []
        _destinations = d.pop("destinations")
        for destinations_item_data in _destinations:
            destinations_item = AppBlockedEgressDestination.from_dict(destinations_item_data)

            destinations.append(destinations_item)

        total = d.pop("total")

        truncated = d.pop("truncated")

        app_blocked_egress_response = cls(
            app=app,
            since=since,
            until=until,
            destinations=destinations,
            total=total,
            truncated=truncated,
        )

        app_blocked_egress_response.additional_properties = d
        return app_blocked_egress_response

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
