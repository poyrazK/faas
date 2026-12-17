from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.deployment_build_cache_reason import DeploymentBuildCacheReason, check_deployment_build_cache_reason
from ..models.deployment_build_cache_status import DeploymentBuildCacheStatus, check_deployment_build_cache_status
from ..types import UNSET, Unset

T = TypeVar("T", bound="DeploymentBuildCache")


@_attrs_define
class DeploymentBuildCache:
    """Builder cache lookup result and optional dependency restore details for this build attempt."""

    status: DeploymentBuildCacheStatus
    reason: DeploymentBuildCacheReason
    """Observed lookup result or a verified input difference from the older live deployment in the same app and
    scope."""
    dependencies_restored: bool | Unset = UNSET
    """True when the builder received a prior BuildKit cache. Individual steps can still miss. Omitted when no
    restore was attempted or reported."""
    previous_deployment: str | Unset = UNSET
    """Deployment compared for source_changed or recipe_changed. It need not have produced a cached image."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        reason: str = self.reason

        dependencies_restored = self.dependencies_restored

        previous_deployment = self.previous_deployment

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "reason": reason,
            }
        )
        if dependencies_restored is not UNSET:
            field_dict["dependencies_restored"] = dependencies_restored
        if previous_deployment is not UNSET:
            field_dict["previous_deployment"] = previous_deployment

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        status = check_deployment_build_cache_status(d.pop("status"))

        reason = check_deployment_build_cache_reason(d.pop("reason"))

        dependencies_restored = d.pop("dependencies_restored", UNSET)

        previous_deployment = d.pop("previous_deployment", UNSET)

        deployment_build_cache = cls(
            status=status,
            reason=reason,
            dependencies_restored=dependencies_restored,
            previous_deployment=previous_deployment,
        )

        deployment_build_cache.additional_properties = d
        return deployment_build_cache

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
