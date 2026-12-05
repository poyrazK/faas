from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.event_routing_impact_example import EventRoutingImpactExample
    from ..models.event_routing_impact_response_gain_reasons import EventRoutingImpactResponseGainReasons
    from ..models.event_routing_impact_response_loss_reasons import EventRoutingImpactResponseLossReasons


T = TypeVar("T", bound="EventRoutingImpactResponse")


@_attrs_define
class EventRoutingImpactResponse:
    """How a proposed subscription set changes matches in the retained production sample."""

    from_: datetime.datetime
    until: datetime.datetime
    cutoff_at: datetime.datetime
    """Actual exclusive acceptance cutoff."""
    examined_count: int
    active_match_count: int
    """Total active subscription matches across examined events."""
    proposed_match_count: int
    """Total proposed subscription matches across examined events."""
    gained_event_count: int
    lost_event_count: int
    gain_reasons: EventRoutingImpactResponseGainReasons
    loss_reasons: EventRoutingImpactResponseLossReasons
    examples: list[EventRoutingImpactExample]
    truncated: bool
    """More retained events fell within the acceptance window than were examined."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        from_ = self.from_.isoformat()

        until = self.until.isoformat()

        cutoff_at = self.cutoff_at.isoformat()

        examined_count = self.examined_count

        active_match_count = self.active_match_count

        proposed_match_count = self.proposed_match_count

        gained_event_count = self.gained_event_count

        lost_event_count = self.lost_event_count

        gain_reasons = self.gain_reasons.to_dict()

        loss_reasons = self.loss_reasons.to_dict()

        examples = []
        for examples_item_data in self.examples:
            examples_item = examples_item_data.to_dict()
            examples.append(examples_item)

        truncated = self.truncated

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "from": from_,
                "until": until,
                "cutoff_at": cutoff_at,
                "examined_count": examined_count,
                "active_match_count": active_match_count,
                "proposed_match_count": proposed_match_count,
                "gained_event_count": gained_event_count,
                "lost_event_count": lost_event_count,
                "gain_reasons": gain_reasons,
                "loss_reasons": loss_reasons,
                "examples": examples,
                "truncated": truncated,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.event_routing_impact_example import EventRoutingImpactExample
        from ..models.event_routing_impact_response_gain_reasons import EventRoutingImpactResponseGainReasons
        from ..models.event_routing_impact_response_loss_reasons import EventRoutingImpactResponseLossReasons

        d = dict(src_dict)
        from_ = datetime.datetime.fromisoformat(d.pop("from"))

        until = datetime.datetime.fromisoformat(d.pop("until"))

        cutoff_at = datetime.datetime.fromisoformat(d.pop("cutoff_at"))

        examined_count = d.pop("examined_count")

        active_match_count = d.pop("active_match_count")

        proposed_match_count = d.pop("proposed_match_count")

        gained_event_count = d.pop("gained_event_count")

        lost_event_count = d.pop("lost_event_count")

        gain_reasons = EventRoutingImpactResponseGainReasons.from_dict(d.pop("gain_reasons"))

        loss_reasons = EventRoutingImpactResponseLossReasons.from_dict(d.pop("loss_reasons"))

        examples = []
        _examples = d.pop("examples")
        for examples_item_data in _examples:
            examples_item = EventRoutingImpactExample.from_dict(examples_item_data)

            examples.append(examples_item)

        truncated = d.pop("truncated")

        event_routing_impact_response = cls(
            from_=from_,
            until=until,
            cutoff_at=cutoff_at,
            examined_count=examined_count,
            active_match_count=active_match_count,
            proposed_match_count=proposed_match_count,
            gained_event_count=gained_event_count,
            lost_event_count=lost_event_count,
            gain_reasons=gain_reasons,
            loss_reasons=loss_reasons,
            examples=examples,
            truncated=truncated,
        )

        event_routing_impact_response.additional_properties = d
        return event_routing_impact_response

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
