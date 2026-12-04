from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="EdgeRuleCacheWakeReasons")


@_attrs_define
class EdgeRuleCacheWakeReasons:
    """Sampled reasons for eligible GET requests that admitted a wake."""

    expired_copy: int
    no_usable_copy: int
    cache_store_unavailable: int
    unknown: int
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        expired_copy = self.expired_copy

        no_usable_copy = self.no_usable_copy

        cache_store_unavailable = self.cache_store_unavailable

        unknown = self.unknown

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "expired_copy": expired_copy,
                "no_usable_copy": no_usable_copy,
                "cache_store_unavailable": cache_store_unavailable,
                "unknown": unknown,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        expired_copy = d.pop("expired_copy")

        no_usable_copy = d.pop("no_usable_copy")

        cache_store_unavailable = d.pop("cache_store_unavailable")

        unknown = d.pop("unknown")

        edge_rule_cache_wake_reasons = cls(
            expired_copy=expired_copy,
            no_usable_copy=no_usable_copy,
            cache_store_unavailable=cache_store_unavailable,
            unknown=unknown,
        )

        edge_rule_cache_wake_reasons.additional_properties = d
        return edge_rule_cache_wake_reasons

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
