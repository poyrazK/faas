from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="RedisCacheUnbinding")


@_attrs_define
class RedisCacheUnbinding:
    """The access that was removed, and the variable that was unset."""

    cache: str
    app: str
    env_unset: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        cache = self.cache

        app = self.app

        env_unset = self.env_unset

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "cache": cache,
                "app": app,
            }
        )
        if env_unset is not UNSET:
            field_dict["env_unset"] = env_unset

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        cache = d.pop("cache")

        app = d.pop("app")

        env_unset = d.pop("env_unset", UNSET)

        redis_cache_unbinding = cls(
            cache=cache,
            app=app,
            env_unset=env_unset,
        )

        redis_cache_unbinding.additional_properties = d
        return redis_cache_unbinding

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
