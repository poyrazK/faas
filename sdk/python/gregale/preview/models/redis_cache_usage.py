from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="RedisCacheUsage")


@_attrs_define
class RedisCacheUsage:
    """Memory, keys and hit counts of a cache. Counters start again when the cache restarts."""

    sampled_at: datetime.datetime
    used_memory_bytes: int
    max_memory_bytes: int
    used_memory_pct: float
    keys: int
    evicted_keys: int
    expired_keys: int
    keyspace_hits: int
    keyspace_misses: int
    connected_clients: int
    uptime_seconds: int
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        sampled_at = self.sampled_at.isoformat()

        used_memory_bytes = self.used_memory_bytes

        max_memory_bytes = self.max_memory_bytes

        used_memory_pct = self.used_memory_pct

        keys = self.keys

        evicted_keys = self.evicted_keys

        expired_keys = self.expired_keys

        keyspace_hits = self.keyspace_hits

        keyspace_misses = self.keyspace_misses

        connected_clients = self.connected_clients

        uptime_seconds = self.uptime_seconds

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "sampled_at": sampled_at,
                "used_memory_bytes": used_memory_bytes,
                "max_memory_bytes": max_memory_bytes,
                "used_memory_pct": used_memory_pct,
                "keys": keys,
                "evicted_keys": evicted_keys,
                "expired_keys": expired_keys,
                "keyspace_hits": keyspace_hits,
                "keyspace_misses": keyspace_misses,
                "connected_clients": connected_clients,
                "uptime_seconds": uptime_seconds,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        sampled_at = datetime.datetime.fromisoformat(d.pop("sampled_at"))

        used_memory_bytes = d.pop("used_memory_bytes")

        max_memory_bytes = d.pop("max_memory_bytes")

        used_memory_pct = d.pop("used_memory_pct")

        keys = d.pop("keys")

        evicted_keys = d.pop("evicted_keys")

        expired_keys = d.pop("expired_keys")

        keyspace_hits = d.pop("keyspace_hits")

        keyspace_misses = d.pop("keyspace_misses")

        connected_clients = d.pop("connected_clients")

        uptime_seconds = d.pop("uptime_seconds")

        redis_cache_usage = cls(
            sampled_at=sampled_at,
            used_memory_bytes=used_memory_bytes,
            max_memory_bytes=max_memory_bytes,
            used_memory_pct=used_memory_pct,
            keys=keys,
            evicted_keys=evicted_keys,
            expired_keys=expired_keys,
            keyspace_hits=keyspace_hits,
            keyspace_misses=keyspace_misses,
            connected_clients=connected_clients,
            uptime_seconds=uptime_seconds,
        )

        redis_cache_usage.additional_properties = d
        return redis_cache_usage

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
