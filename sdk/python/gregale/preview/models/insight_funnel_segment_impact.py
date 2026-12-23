from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="InsightFunnelSegmentImpact")


@_attrs_define
class InsightFunnelSegmentImpact:
    """Conversion contribution and its two effects as fractions, available with complete data and entrants in both periods."""

    contribution: float
    conversion_rate_effect: float
    entrant_mix_effect: float
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        contribution = self.contribution

        conversion_rate_effect = self.conversion_rate_effect

        entrant_mix_effect = self.entrant_mix_effect

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "contribution": contribution,
                "conversion_rate_effect": conversion_rate_effect,
                "entrant_mix_effect": entrant_mix_effect,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        contribution = d.pop("contribution")

        conversion_rate_effect = d.pop("conversion_rate_effect")

        entrant_mix_effect = d.pop("entrant_mix_effect")

        insight_funnel_segment_impact = cls(
            contribution=contribution,
            conversion_rate_effect=conversion_rate_effect,
            entrant_mix_effect=entrant_mix_effect,
        )

        insight_funnel_segment_impact.additional_properties = d
        return insight_funnel_segment_impact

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
