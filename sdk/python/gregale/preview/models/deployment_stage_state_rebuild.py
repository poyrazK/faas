from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.deployment_stage_state_rebuild_cache_mode import (
    DeploymentStageStateRebuildCacheMode,
    check_deployment_stage_state_rebuild_cache_mode,
)

T = TypeVar("T", bound="DeploymentStageStateRebuild")


@_attrs_define
class DeploymentStageStateRebuild:
    """Exact deployment and cache mode selected when this rebuild was accepted."""

    original_deployment_id: str
    cache_mode: DeploymentStageStateRebuildCacheMode
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        original_deployment_id = self.original_deployment_id

        cache_mode: str = self.cache_mode

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "original_deployment_id": original_deployment_id,
                "cache_mode": cache_mode,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        original_deployment_id = d.pop("original_deployment_id")

        cache_mode = check_deployment_stage_state_rebuild_cache_mode(d.pop("cache_mode"))

        deployment_stage_state_rebuild = cls(
            original_deployment_id=original_deployment_id,
            cache_mode=cache_mode,
        )

        deployment_stage_state_rebuild.additional_properties = d
        return deployment_stage_state_rebuild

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
