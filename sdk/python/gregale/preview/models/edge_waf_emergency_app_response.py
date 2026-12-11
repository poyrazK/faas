from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.edge_waf_emergency_app_response_matches import (
    EdgeWAFEmergencyAppResponseMatches,
    check_edge_waf_emergency_app_response_matches,
)
from ..models.edge_waf_emergency_app_response_window import (
    EdgeWAFEmergencyAppResponseWindow,
    check_edge_waf_emergency_app_response_window,
)
from ..types import UNSET, Unset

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
    window: EdgeWAFEmergencyAppResponseWindow | Unset = UNSET
    """Window of the match counts; set on GET only."""
    matches: EdgeWAFEmergencyAppResponseMatches | Unset = UNSET
    """Whether the match counts were read: unavailable when the metrics store did not answer, not_configured when
    none is set up. Set on GET only."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app_id = str(self.app_id)

        rules = []
        for rules_item_data in self.rules:
            rules_item = rules_item_data.to_dict()
            rules.append(rules_item)

        exclusions = self.exclusions

        max_exclusions = self.max_exclusions

        window: str | Unset = UNSET
        if not isinstance(self.window, Unset):
            window = self.window

        matches: str | Unset = UNSET
        if not isinstance(self.matches, Unset):
            matches = self.matches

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
        if window is not UNSET:
            field_dict["window"] = window
        if matches is not UNSET:
            field_dict["matches"] = matches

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

        _window = d.pop("window", UNSET)
        window: EdgeWAFEmergencyAppResponseWindow | Unset
        if isinstance(_window, Unset):
            window = UNSET
        else:
            window = check_edge_waf_emergency_app_response_window(_window)

        _matches = d.pop("matches", UNSET)
        matches: EdgeWAFEmergencyAppResponseMatches | Unset
        if isinstance(_matches, Unset):
            matches = UNSET
        else:
            matches = check_edge_waf_emergency_app_response_matches(_matches)

        edge_waf_emergency_app_response = cls(
            app_id=app_id,
            rules=rules,
            exclusions=exclusions,
            max_exclusions=max_exclusions,
            window=window,
            matches=matches,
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
