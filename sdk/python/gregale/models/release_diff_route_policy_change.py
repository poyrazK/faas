from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_diff_route_policy_change_change import (
    ReleaseDiffRoutePolicyChangeChange,
    check_release_diff_route_policy_change_change,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_diff_route_rule import ReleaseDiffRouteRule


T = TypeVar("T", bound="ReleaseDiffRoutePolicyChange")


@_attrs_define
class ReleaseDiffRoutePolicyChange:
    """An added, removed, or modified gateway rule with its before and after values."""

    rule_id: str
    change: ReleaseDiffRoutePolicyChangeChange
    changed_fields: list[str] | Unset = UNSET
    before: ReleaseDiffRouteRule | Unset = UNSET
    """Rule metadata and the captured numeric rate for throttle rules. Hostnames, header conditions, and raw
    actions are excluded."""
    after: ReleaseDiffRouteRule | Unset = UNSET
    """Rule metadata and the captured numeric rate for throttle rules. Hostnames, header conditions, and raw
    actions are excluded."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        rule_id = self.rule_id

        change: str = self.change

        changed_fields: list[str] | Unset = UNSET
        if not isinstance(self.changed_fields, Unset):
            changed_fields = self.changed_fields

        before: dict[str, Any] | Unset = UNSET
        if not isinstance(self.before, Unset):
            before = self.before.to_dict()

        after: dict[str, Any] | Unset = UNSET
        if not isinstance(self.after, Unset):
            after = self.after.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "rule_id": rule_id,
                "change": change,
            }
        )
        if changed_fields is not UNSET:
            field_dict["changed_fields"] = changed_fields
        if before is not UNSET:
            field_dict["before"] = before
        if after is not UNSET:
            field_dict["after"] = after

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_diff_route_rule import ReleaseDiffRouteRule

        d = dict(src_dict)
        rule_id = d.pop("rule_id")

        change = check_release_diff_route_policy_change_change(d.pop("change"))

        changed_fields = cast(list[str], d.pop("changed_fields", UNSET))

        _before = d.pop("before", UNSET)
        before: ReleaseDiffRouteRule | Unset
        if isinstance(_before, Unset):
            before = UNSET
        else:
            before = ReleaseDiffRouteRule.from_dict(_before)

        _after = d.pop("after", UNSET)
        after: ReleaseDiffRouteRule | Unset
        if isinstance(_after, Unset):
            after = UNSET
        else:
            after = ReleaseDiffRouteRule.from_dict(_after)

        release_diff_route_policy_change = cls(
            rule_id=rule_id,
            change=change,
            changed_fields=changed_fields,
            before=before,
            after=after,
        )

        release_diff_route_policy_change.additional_properties = d
        return release_diff_route_policy_change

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
