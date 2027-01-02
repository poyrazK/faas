from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.redis_cache import RedisCache


T = TypeVar("T", bound="RedisCacheChange")


@_attrs_define
class RedisCacheChange:
    """The cache after a change, and the deployment that applies it."""

    cache: RedisCache
    """A managed Redis-compatible cache. Single reads include its latest usage sample."""
    deployment_id: str
    up_to_date: bool | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        cache = self.cache.to_dict()

        deployment_id = self.deployment_id

        up_to_date = self.up_to_date

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "cache": cache,
                "deployment_id": deployment_id,
            }
        )
        if up_to_date is not UNSET:
            field_dict["up_to_date"] = up_to_date

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.redis_cache import RedisCache

        d = dict(src_dict)
        cache = RedisCache.from_dict(d.pop("cache"))

        deployment_id = d.pop("deployment_id")

        up_to_date = d.pop("up_to_date", UNSET)

        redis_cache_change = cls(
            cache=cache,
            deployment_id=deployment_id,
            up_to_date=up_to_date,
        )

        redis_cache_change.additional_properties = d
        return redis_cache_change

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
