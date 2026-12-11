from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="EventRoutingImpactChange")


@_attrs_define
class EventRoutingImpactChange:
    """A change in match counts for one source and event-type pattern."""

    source: str
    type_: str
    active_matches: int
    proposed_matches: int
    reasons: list[str]
    """Nonmatch reasons on the side with fewer matches, or a subscription addition or removal."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        source = self.source

        type_ = self.type_

        active_matches = self.active_matches

        proposed_matches = self.proposed_matches

        reasons = self.reasons

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "source": source,
                "type": type_,
                "active_matches": active_matches,
                "proposed_matches": proposed_matches,
                "reasons": reasons,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        source = d.pop("source")

        type_ = d.pop("type")

        active_matches = d.pop("active_matches")

        proposed_matches = d.pop("proposed_matches")

        reasons = cast(list[str], d.pop("reasons"))

        event_routing_impact_change = cls(
            source=source,
            type_=type_,
            active_matches=active_matches,
            proposed_matches=proposed_matches,
            reasons=reasons,
        )

        event_routing_impact_change.additional_properties = d
        return event_routing_impact_change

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
