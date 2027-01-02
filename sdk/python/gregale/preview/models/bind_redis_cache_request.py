from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="BindRedisCacheRequest")


@_attrs_define
class BindRedisCacheRequest:
    """The app that can use the cache, and the environment variable to set."""

    app: str
    env_key: str | Unset = UNSET
    replace: bool | Unset = UNSET
    source: str | Unset = UNSET
    environment: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app = self.app

        env_key = self.env_key

        replace = self.replace

        source = self.source

        environment = self.environment

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app": app,
            }
        )
        if env_key is not UNSET:
            field_dict["env_key"] = env_key
        if replace is not UNSET:
            field_dict["replace"] = replace
        if source is not UNSET:
            field_dict["source"] = source
        if environment is not UNSET:
            field_dict["environment"] = environment

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        app = d.pop("app")

        env_key = d.pop("env_key", UNSET)

        replace = d.pop("replace", UNSET)

        source = d.pop("source", UNSET)

        environment = d.pop("environment", UNSET)

        bind_redis_cache_request = cls(
            app=app,
            env_key=env_key,
            replace=replace,
            source=source,
            environment=environment,
        )

        bind_redis_cache_request.additional_properties = d
        return bind_redis_cache_request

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
