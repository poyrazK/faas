from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.edge_waf_promotion_mode import EdgeWAFPromotionMode, check_edge_waf_promotion_mode
from ..models.edge_waf_promotion_rule_mode import EdgeWAFPromotionRuleMode, check_edge_waf_promotion_rule_mode
from ..types import UNSET, Unset

T = TypeVar("T", bound="EdgeWAFPromotion")


@_attrs_define
class EdgeWAFPromotion:
    """An offer to switch one observe or warn WAF rule to block."""

    rule_id: str
    """The WAF rule's id."""
    mode: EdgeWAFPromotionMode
    """The rule's WAF mode now (block only on a log-mode rule, which is never scored)."""
    rule_mode: EdgeWAFPromotionRuleMode
    """The rule's edge-rule mode now; a log-mode rule must also be enforced."""
    paranoia_level: int
    """The rule's paranoia level now; block runs at level 1."""
    reason: str
    """What the review showed."""
    rule_name: str | Unset = UNSET
    """The WAF rule's name."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        rule_id = self.rule_id

        mode: str = self.mode

        rule_mode: str = self.rule_mode

        paranoia_level = self.paranoia_level

        reason = self.reason

        rule_name = self.rule_name

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "rule_id": rule_id,
                "mode": mode,
                "rule_mode": rule_mode,
                "paranoia_level": paranoia_level,
                "reason": reason,
            }
        )
        if rule_name is not UNSET:
            field_dict["rule_name"] = rule_name

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        rule_id = d.pop("rule_id")

        mode = check_edge_waf_promotion_mode(d.pop("mode"))

        rule_mode = check_edge_waf_promotion_rule_mode(d.pop("rule_mode"))

        paranoia_level = d.pop("paranoia_level")

        reason = d.pop("reason")

        rule_name = d.pop("rule_name", UNSET)

        edge_waf_promotion = cls(
            rule_id=rule_id,
            mode=mode,
            rule_mode=rule_mode,
            paranoia_level=paranoia_level,
            reason=reason,
            rule_name=rule_name,
        )

        edge_waf_promotion.additional_properties = d
        return edge_waf_promotion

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
