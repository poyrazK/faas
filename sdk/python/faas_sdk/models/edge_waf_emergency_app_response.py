from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.edge_waf_emergency_app_rule import EdgeWAFEmergencyAppRule


T = TypeVar("T", bound="EdgeWAFEmergencyAppResponse")


@_attrs_define
class EdgeWAFEmergencyAppResponse:
    """The Gregale WAF emergency rules that check an app's requests, and the ones it excludes."""

    app_id: UUID
    rules: list[EdgeWAFEmergencyAppRule]
    """Active rules (observe or block)."""
    exclusions: list[str]
    """Every rule the app excludes, including rules Gregale has since retired."""
    max_exclusions: int
    """Most rules one app can exclude."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app_id = str(self.app_id)

        rules = []
        for rules_item_data in self.rules:
            rules_item = rules_item_data.to_dict()
            rules.append(rules_item)

        exclusions = self.exclusions

        max_exclusions = self.max_exclusions

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app_id": app_id,
                "rules": rules,
                "exclusions": exclusions,
                "max_exclusions": max_exclusions,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.edge_waf_emergency_app_rule import EdgeWAFEmergencyAppRule

        d = dict(src_dict)
        app_id = UUID(d.pop("app_id"))

        rules = []
        _rules = d.pop("rules")
        for rules_item_data in _rules:
            rules_item = EdgeWAFEmergencyAppRule.from_dict(rules_item_data)

            rules.append(rules_item)

        exclusions = cast(list[str], d.pop("exclusions"))

        max_exclusions = d.pop("max_exclusions")

        edge_waf_emergency_app_response = cls(
            app_id=app_id,
            rules=rules,
            exclusions=exclusions,
            max_exclusions=max_exclusions,
        )

        edge_waf_emergency_app_response.additional_properties = d
        return edge_waf_emergency_app_response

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
