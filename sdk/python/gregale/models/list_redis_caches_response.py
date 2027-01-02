from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.redis_cache import RedisCache


T = TypeVar("T", bound="ListRedisCachesResponse")


@_attrs_define
class ListRedisCachesResponse:
    """The account's caches and how many its plan allows."""

    caches: list[RedisCache]
    limit: int
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        caches = []
        for caches_item_data in self.caches:
            caches_item = caches_item_data.to_dict()
            caches.append(caches_item)

        limit = self.limit

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "caches": caches,
                "limit": limit,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.redis_cache import RedisCache

        d = dict(src_dict)
        caches = []
        _caches = d.pop("caches")
        for caches_item_data in _caches:
            caches_item = RedisCache.from_dict(caches_item_data)

            caches.append(caches_item)

        limit = d.pop("limit")

        list_redis_caches_response = cls(
            caches=caches,
            limit=limit,
        )

        list_redis_caches_response.additional_properties = d
        return list_redis_caches_response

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
