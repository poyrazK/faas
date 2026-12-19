from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.insight_funnel_account_event import InsightFunnelAccountEvent
    from ..models.insight_funnel_following_event import InsightFunnelFollowingEvent


T = TypeVar("T", bound="InsightFunnelAccount")


@_attrs_define
class InsightFunnelAccount:
    """Insight funnel account."""

    customer_id: UUID
    window_ends_at: datetime.datetime
    events: list[InsightFunnelAccountEvent]
    name: str | Unset = UNSET
    external_ref: str | Unset = UNSET
    breakdown: str | Unset = UNSET
    elapsed_ms: float | Unset = UNSET
    """Time in milliseconds from the preceding matched step when sorted by slowest."""
    next_event: InsightFunnelFollowingEvent | Unset = UNSET
    """Insight funnel following event."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        customer_id = str(self.customer_id)

        window_ends_at = self.window_ends_at.isoformat()

        events = []
        for events_item_data in self.events:
            events_item = events_item_data.to_dict()
            events.append(events_item)

        name = self.name

        external_ref = self.external_ref

        breakdown = self.breakdown

        elapsed_ms = self.elapsed_ms

        next_event: dict[str, Any] | Unset = UNSET
        if not isinstance(self.next_event, Unset):
            next_event = self.next_event.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "customer_id": customer_id,
                "window_ends_at": window_ends_at,
                "events": events,
            }
        )
        if name is not UNSET:
            field_dict["name"] = name
        if external_ref is not UNSET:
            field_dict["external_ref"] = external_ref
        if breakdown is not UNSET:
            field_dict["breakdown"] = breakdown
        if elapsed_ms is not UNSET:
            field_dict["elapsed_ms"] = elapsed_ms
        if next_event is not UNSET:
            field_dict["next_event"] = next_event

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.insight_funnel_account_event import InsightFunnelAccountEvent
        from ..models.insight_funnel_following_event import InsightFunnelFollowingEvent

        d = dict(src_dict)
        customer_id = UUID(d.pop("customer_id"))

        window_ends_at = datetime.datetime.fromisoformat(d.pop("window_ends_at"))

        events = []
        _events = d.pop("events")
        for events_item_data in _events:
            events_item = InsightFunnelAccountEvent.from_dict(events_item_data)

            events.append(events_item)

        name = d.pop("name", UNSET)

        external_ref = d.pop("external_ref", UNSET)

        breakdown = d.pop("breakdown", UNSET)

        elapsed_ms = d.pop("elapsed_ms", UNSET)

        _next_event = d.pop("next_event", UNSET)
        next_event: InsightFunnelFollowingEvent | Unset
        if isinstance(_next_event, Unset):
            next_event = UNSET
        else:
            next_event = InsightFunnelFollowingEvent.from_dict(_next_event)

        insight_funnel_account = cls(
            customer_id=customer_id,
            window_ends_at=window_ends_at,
            events=events,
            name=name,
            external_ref=external_ref,
            breakdown=breakdown,
            elapsed_ms=elapsed_ms,
            next_event=next_event,
        )

        insight_funnel_account.additional_properties = d
        return insight_funnel_account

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
