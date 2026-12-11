from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.edge_rule_cache_activity_row import EdgeRuleCacheActivityRow


T = TypeVar("T", bound="EdgeRuleCacheActivity")


@_attrs_define
class EdgeRuleCacheActivity:
    """Observed cache activity over the selected window, grouped by cache rule."""

    from_: datetime.datetime
    until: datetime.datetime
    available: bool
    rules: list[EdgeRuleCacheActivityRow]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        from_ = self.from_.isoformat()

        until = self.until.isoformat()

        available = self.available

        rules = []
        for rules_item_data in self.rules:
            rules_item = rules_item_data.to_dict()
            rules.append(rules_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "from": from_,
                "until": until,
                "available": available,
                "rules": rules,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.edge_rule_cache_activity_row import EdgeRuleCacheActivityRow

        d = dict(src_dict)
        from_ = datetime.datetime.fromisoformat(d.pop("from"))

        until = datetime.datetime.fromisoformat(d.pop("until"))

        available = d.pop("available")

        rules = []
        _rules = d.pop("rules")
        for rules_item_data in _rules:
            rules_item = EdgeRuleCacheActivityRow.from_dict(rules_item_data)

            rules.append(rules_item)

        edge_rule_cache_activity = cls(
            from_=from_,
            until=until,
            available=available,
            rules=rules,
        )

        edge_rule_cache_activity.additional_properties = d
        return edge_rule_cache_activity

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
