from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.event_subscription_spec import EventSubscriptionSpec


T = TypeVar("T", bound="EventRoutingImpactRequest")


@_attrs_define
class EventRoutingImpactRequest:
    """A retention window and proposed subscription set for a routing comparison."""

    from_: datetime.datetime
    """Inclusive platform acceptance time."""
    until: datetime.datetime
    """Exclusive platform acceptance time."""
    event_subscriptions: list[EventSubscriptionSpec]
    """Proposed production subscription set. An empty array compares against removing every active subscription."""
    limit: int | Unset = 50
    """Maximum retained envelopes examined."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        from_ = self.from_.isoformat()

        until = self.until.isoformat()

        event_subscriptions = []
        for event_subscriptions_item_data in self.event_subscriptions:
            event_subscriptions_item = event_subscriptions_item_data.to_dict()
            event_subscriptions.append(event_subscriptions_item)

        limit = self.limit

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "from": from_,
                "until": until,
                "event_subscriptions": event_subscriptions,
            }
        )
        if limit is not UNSET:
            field_dict["limit"] = limit

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.event_subscription_spec import EventSubscriptionSpec

        d = dict(src_dict)
        from_ = datetime.datetime.fromisoformat(d.pop("from"))

        until = datetime.datetime.fromisoformat(d.pop("until"))

        event_subscriptions = []
        _event_subscriptions = d.pop("event_subscriptions")
        for event_subscriptions_item_data in _event_subscriptions:
            event_subscriptions_item = EventSubscriptionSpec.from_dict(event_subscriptions_item_data)

            event_subscriptions.append(event_subscriptions_item)

        limit = d.pop("limit", UNSET)

        event_routing_impact_request = cls(
            from_=from_,
            until=until,
            event_subscriptions=event_subscriptions,
            limit=limit,
        )

        event_routing_impact_request.additional_properties = d
        return event_routing_impact_request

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
