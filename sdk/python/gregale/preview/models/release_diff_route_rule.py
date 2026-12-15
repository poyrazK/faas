from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_diff_route_rule_validation_mode import (
    ReleaseDiffRouteRuleValidationMode,
    check_release_diff_route_rule_validation_mode,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="ReleaseDiffRouteRule")


@_attrs_define
class ReleaseDiffRouteRule:
    """Rule metadata and the captured numeric rate for throttle rules. Hostnames, header conditions, and raw actions are
    excluded.

    """

    kind: str
    host_scoped: bool
    header_condition_count: int
    priority: int
    enabled: bool
    match_path: str | Unset = UNSET
    match_methods: list[str] | Unset = UNSET
    validation_mode: ReleaseDiffRouteRuleValidationMode | Unset = UNSET
    requests_per_second: float | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        kind = self.kind

        host_scoped = self.host_scoped

        header_condition_count = self.header_condition_count

        priority = self.priority

        enabled = self.enabled

        match_path = self.match_path

        match_methods: list[str] | Unset = UNSET
        if not isinstance(self.match_methods, Unset):
            match_methods = self.match_methods

        validation_mode: str | Unset = UNSET
        if not isinstance(self.validation_mode, Unset):
            validation_mode = self.validation_mode

        requests_per_second = self.requests_per_second

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "kind": kind,
                "host_scoped": host_scoped,
                "header_condition_count": header_condition_count,
                "priority": priority,
                "enabled": enabled,
            }
        )
        if match_path is not UNSET:
            field_dict["match_path"] = match_path
        if match_methods is not UNSET:
            field_dict["match_methods"] = match_methods
        if validation_mode is not UNSET:
            field_dict["validation_mode"] = validation_mode
        if requests_per_second is not UNSET:
            field_dict["requests_per_second"] = requests_per_second

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        kind = d.pop("kind")

        host_scoped = d.pop("host_scoped")

        header_condition_count = d.pop("header_condition_count")

        priority = d.pop("priority")

        enabled = d.pop("enabled")

        match_path = d.pop("match_path", UNSET)

        match_methods = cast(list[str], d.pop("match_methods", UNSET))

        _validation_mode = d.pop("validation_mode", UNSET)
        validation_mode: ReleaseDiffRouteRuleValidationMode | Unset
        if isinstance(_validation_mode, Unset):
            validation_mode = UNSET
        else:
            validation_mode = check_release_diff_route_rule_validation_mode(_validation_mode)

        requests_per_second = d.pop("requests_per_second", UNSET)

        release_diff_route_rule = cls(
            kind=kind,
            host_scoped=host_scoped,
            header_condition_count=header_condition_count,
            priority=priority,
            enabled=enabled,
            match_path=match_path,
            match_methods=match_methods,
            validation_mode=validation_mode,
            requests_per_second=requests_per_second,
        )

        release_diff_route_rule.additional_properties = d
        return release_diff_route_rule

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
