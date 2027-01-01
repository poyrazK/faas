from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="UpdateRedisCacheRequest")


@_attrs_define
class UpdateRedisCacheRequest:
    """New cache settings. Set evict to allow a resize that drops keys."""

    memory_mb: int | Unset = UNSET
    eviction_policy: str | Unset = UNSET
    evict: bool | Unset = UNSET
    idle_timeout_s: int | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        memory_mb = self.memory_mb

        eviction_policy = self.eviction_policy

        evict = self.evict

        idle_timeout_s = self.idle_timeout_s

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update({})
        if memory_mb is not UNSET:
            field_dict["memory_mb"] = memory_mb
        if eviction_policy is not UNSET:
            field_dict["eviction_policy"] = eviction_policy
        if evict is not UNSET:
            field_dict["evict"] = evict
        if idle_timeout_s is not UNSET:
            field_dict["idle_timeout_s"] = idle_timeout_s

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        memory_mb = d.pop("memory_mb", UNSET)

        eviction_policy = d.pop("eviction_policy", UNSET)

        evict = d.pop("evict", UNSET)

        idle_timeout_s = d.pop("idle_timeout_s", UNSET)

        update_redis_cache_request = cls(
            memory_mb=memory_mb,
            eviction_policy=eviction_policy,
            evict=evict,
            idle_timeout_s=idle_timeout_s,
        )

        update_redis_cache_request.additional_properties = d
        return update_redis_cache_request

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
