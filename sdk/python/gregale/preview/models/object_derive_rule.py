from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define

from ..models.object_derive_rule_managed_by import ObjectDeriveRuleManagedBy, check_object_derive_rule_managed_by
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.object_derive_rule_values import ObjectDeriveRuleValues


T = TypeVar("T", bound="ObjectDeriveRule")


@_attrs_define
class ObjectDeriveRule:
    """Renders a missing object of a public bucket through the app."""

    name: str
    pattern: str
    """Object key pattern: {name} matches one path segment, {name...} the rest of the key."""
    route: str
    """App path Gregale calls with the placeholders as query parameters."""
    source: str | Unset = UNSET
    """Key template of the object rendered from; when set the source must exist before the app is woken."""
    values: ObjectDeriveRuleValues | Unset = UNSET
    """Allowed values per placeholder."""
    max_bytes: int | Unset = UNSET
    """Largest rendered object stored; default 10 MiB."""
    enabled: bool | Unset = True
    managed_by: ObjectDeriveRuleManagedBy | Unset = UNSET

    def to_dict(self) -> dict[str, Any]:
        name = self.name

        pattern = self.pattern

        route = self.route

        source = self.source

        values: dict[str, Any] | Unset = UNSET
        if not isinstance(self.values, Unset):
            values = self.values.to_dict()

        max_bytes = self.max_bytes

        enabled = self.enabled

        managed_by: str | Unset = UNSET
        if not isinstance(self.managed_by, Unset):
            managed_by = self.managed_by

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "name": name,
                "pattern": pattern,
                "route": route,
            }
        )
        if source is not UNSET:
            field_dict["source"] = source
        if values is not UNSET:
            field_dict["values"] = values
        if max_bytes is not UNSET:
            field_dict["max_bytes"] = max_bytes
        if enabled is not UNSET:
            field_dict["enabled"] = enabled
        if managed_by is not UNSET:
            field_dict["managed_by"] = managed_by

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.object_derive_rule_values import ObjectDeriveRuleValues

        d = dict(src_dict)
        name = d.pop("name")

        pattern = d.pop("pattern")

        route = d.pop("route")

        source = d.pop("source", UNSET)

        _values = d.pop("values", UNSET)
        values: ObjectDeriveRuleValues | Unset
        if isinstance(_values, Unset):
            values = UNSET
        else:
            values = ObjectDeriveRuleValues.from_dict(_values)

        max_bytes = d.pop("max_bytes", UNSET)

        enabled = d.pop("enabled", UNSET)

        _managed_by = d.pop("managed_by", UNSET)
        managed_by: ObjectDeriveRuleManagedBy | Unset
        if isinstance(_managed_by, Unset):
            managed_by = UNSET
        else:
            managed_by = check_object_derive_rule_managed_by(_managed_by)

        object_derive_rule = cls(
            name=name,
            pattern=pattern,
            route=route,
            source=source,
            values=values,
            max_bytes=max_bytes,
            enabled=enabled,
            managed_by=managed_by,
        )

        return object_derive_rule
