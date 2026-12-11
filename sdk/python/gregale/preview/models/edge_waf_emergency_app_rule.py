from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.edge_waf_emergency_app_rule_mode import (
    EdgeWAFEmergencyAppRuleMode,
    check_edge_waf_emergency_app_rule_mode,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="EdgeWAFEmergencyAppRule")


@_attrs_define
class EdgeWAFEmergencyAppRule:
    """One active Gregale WAF emergency rule."""

    id: str
    title: str
    """What the rule stops."""
    reference: str
    """CVE or advisory the rule answers."""
    mode: EdgeWAFEmergencyAppRuleMode
    """observe records matches; block answers 403."""
    excluded: bool
    """The app excludes the rule, so it does not run for this app."""
    observed: int | Unset = UNSET
    """Matches recorded by the rule in observe over the window; 0 unless matches is observed."""
    blocked: int | Unset = UNSET
    """Requests the rule answered 403 over the window; 0 unless matches is observed."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = self.id

        title = self.title

        reference = self.reference

        mode: str = self.mode

        excluded = self.excluded

        observed = self.observed

        blocked = self.blocked

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "title": title,
                "reference": reference,
                "mode": mode,
                "excluded": excluded,
            }
        )
        if observed is not UNSET:
            field_dict["observed"] = observed
        if blocked is not UNSET:
            field_dict["blocked"] = blocked

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        id = d.pop("id")

        title = d.pop("title")

        reference = d.pop("reference")

        mode = check_edge_waf_emergency_app_rule_mode(d.pop("mode"))

        excluded = d.pop("excluded")

        observed = d.pop("observed", UNSET)

        blocked = d.pop("blocked", UNSET)

        edge_waf_emergency_app_rule = cls(
            id=id,
            title=title,
            reference=reference,
            mode=mode,
            excluded=excluded,
            observed=observed,
            blocked=blocked,
        )

        edge_waf_emergency_app_rule.additional_properties = d
        return edge_waf_emergency_app_rule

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
