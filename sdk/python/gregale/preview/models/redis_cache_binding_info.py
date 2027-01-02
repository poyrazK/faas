from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="RedisCacheBindingInfo")


@_attrs_define
class RedisCacheBindingInfo:
    """One app that can use a cache."""

    app: str
    source: str
    env_key: str | Unset = UNSET
    environment: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app = self.app

        source = self.source

        env_key = self.env_key

        environment = self.environment

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app": app,
                "source": source,
            }
        )
        if env_key is not UNSET:
            field_dict["env_key"] = env_key
        if environment is not UNSET:
            field_dict["environment"] = environment

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        app = d.pop("app")

        source = d.pop("source")

        env_key = d.pop("env_key", UNSET)

        environment = d.pop("environment", UNSET)

        redis_cache_binding_info = cls(
            app=app,
            source=source,
            env_key=env_key,
            environment=environment,
        )

        redis_cache_binding_info.additional_properties = d
        return redis_cache_binding_info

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
