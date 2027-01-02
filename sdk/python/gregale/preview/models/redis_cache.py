from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.redis_cache_binding_info import RedisCacheBindingInfo
    from ..models.redis_cache_usage import RedisCacheUsage


T = TypeVar("T", bound="RedisCache")


@_attrs_define
class RedisCache:
    """A managed Redis-compatible cache. Single reads include its latest usage sample."""

    name: str
    app_id: str
    memory_mb: int
    eviction_policy: str
    idle_timeout_s: int
    engine: str
    host: str
    port: int
    status: str
    created_at: datetime.datetime
    state: str | Unset = UNSET
    bound_apps: list[str] | Unset = UNSET
    bindings: list[RedisCacheBindingInfo] | Unset = UNSET
    usage: RedisCacheUsage | Unset = UNSET
    """Memory, keys and hit counts of a cache. Counters start again when the cache restarts."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        name = self.name

        app_id = self.app_id

        memory_mb = self.memory_mb

        eviction_policy = self.eviction_policy

        idle_timeout_s = self.idle_timeout_s

        engine = self.engine

        host = self.host

        port = self.port

        status = self.status

        created_at = self.created_at.isoformat()

        state = self.state

        bound_apps: list[str] | Unset = UNSET
        if not isinstance(self.bound_apps, Unset):
            bound_apps = self.bound_apps

        bindings: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.bindings, Unset):
            bindings = []
            for bindings_item_data in self.bindings:
                bindings_item = bindings_item_data.to_dict()
                bindings.append(bindings_item)

        usage: dict[str, Any] | Unset = UNSET
        if not isinstance(self.usage, Unset):
            usage = self.usage.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "name": name,
                "app_id": app_id,
                "memory_mb": memory_mb,
                "eviction_policy": eviction_policy,
                "idle_timeout_s": idle_timeout_s,
                "engine": engine,
                "host": host,
                "port": port,
                "status": status,
                "created_at": created_at,
            }
        )
        if state is not UNSET:
            field_dict["state"] = state
        if bound_apps is not UNSET:
            field_dict["bound_apps"] = bound_apps
        if bindings is not UNSET:
            field_dict["bindings"] = bindings
        if usage is not UNSET:
            field_dict["usage"] = usage

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.redis_cache_binding_info import RedisCacheBindingInfo
        from ..models.redis_cache_usage import RedisCacheUsage

        d = dict(src_dict)
        name = d.pop("name")

        app_id = d.pop("app_id")

        memory_mb = d.pop("memory_mb")

        eviction_policy = d.pop("eviction_policy")

        idle_timeout_s = d.pop("idle_timeout_s")

        engine = d.pop("engine")

        host = d.pop("host")

        port = d.pop("port")

        status = d.pop("status")

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        state = d.pop("state", UNSET)

        bound_apps = cast(list[str], d.pop("bound_apps", UNSET))

        _bindings = d.pop("bindings", UNSET)
        bindings: list[RedisCacheBindingInfo] | Unset = UNSET
        if _bindings is not UNSET:
            bindings = []
            for bindings_item_data in _bindings:
                bindings_item = RedisCacheBindingInfo.from_dict(bindings_item_data)

                bindings.append(bindings_item)

        _usage = d.pop("usage", UNSET)
        usage: RedisCacheUsage | Unset
        if isinstance(_usage, Unset):
            usage = UNSET
        else:
            usage = RedisCacheUsage.from_dict(_usage)

        redis_cache = cls(
            name=name,
            app_id=app_id,
            memory_mb=memory_mb,
            eviction_policy=eviction_policy,
            idle_timeout_s=idle_timeout_s,
            engine=engine,
            host=host,
            port=port,
            status=status,
            created_at=created_at,
            state=state,
            bound_apps=bound_apps,
            bindings=bindings,
            usage=usage,
        )

        redis_cache.additional_properties = d
        return redis_cache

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
