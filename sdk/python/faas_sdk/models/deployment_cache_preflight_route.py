from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.deployment_cache_preflight_route_reason import (
    DeploymentCachePreflightRouteReason,
    check_deployment_cache_preflight_route_reason,
)
from ..models.deployment_cache_preflight_route_result import (
    DeploymentCachePreflightRouteResult,
    check_deployment_cache_preflight_route_result,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="DeploymentCachePreflightRoute")


@_attrs_define
class DeploymentCachePreflightRoute:
    """The eligibility verdict for one saved route on a running candidate."""

    path: str
    result: DeploymentCachePreflightRouteResult
    reason: DeploymentCachePreflightRouteReason | Unset = UNSET
    http_status: int | Unset = UNSET
    """Status returned by the candidate, when available."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        path = self.path

        result: str = self.result

        reason: str | Unset = UNSET
        if not isinstance(self.reason, Unset):
            reason = self.reason

        http_status = self.http_status

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "path": path,
                "result": result,
            }
        )
        if reason is not UNSET:
            field_dict["reason"] = reason
        if http_status is not UNSET:
            field_dict["http_status"] = http_status

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        path = d.pop("path")

        result = check_deployment_cache_preflight_route_result(d.pop("result"))

        _reason = d.pop("reason", UNSET)
        reason: DeploymentCachePreflightRouteReason | Unset
        if isinstance(_reason, Unset):
            reason = UNSET
        else:
            reason = check_deployment_cache_preflight_route_reason(_reason)

        http_status = d.pop("http_status", UNSET)

        deployment_cache_preflight_route = cls(
            path=path,
            result=result,
            reason=reason,
            http_status=http_status,
        )

        deployment_cache_preflight_route.additional_properties = d
        return deployment_cache_preflight_route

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
