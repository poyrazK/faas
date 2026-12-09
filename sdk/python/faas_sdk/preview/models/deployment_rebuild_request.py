from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.deployment_rebuild_request_cache_mode import (
    DeploymentRebuildRequestCacheMode,
    check_deployment_rebuild_request_cache_mode,
)

T = TypeVar("T", bound="DeploymentRebuildRequest")


@_attrs_define
class DeploymentRebuildRequest:
    """Choose the cache mode and verification inputs for rebuilding a retained deployment."""

    cache_mode: DeploymentRebuildRequestCacheMode
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        cache_mode: str = self.cache_mode

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "cache_mode": cache_mode,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        cache_mode = check_deployment_rebuild_request_cache_mode(d.pop("cache_mode"))

        deployment_rebuild_request = cls(
            cache_mode=cache_mode,
        )

        deployment_rebuild_request.additional_properties = d
        return deployment_rebuild_request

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
