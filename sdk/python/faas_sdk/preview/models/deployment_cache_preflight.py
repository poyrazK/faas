from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.deployment_cache_preflight_route import DeploymentCachePreflightRoute


T = TypeVar("T", bound="DeploymentCachePreflight")


@_attrs_define
class DeploymentCachePreflight:
    """The saved cache routes checked on a running deployment candidate and any preparation deadline."""

    deployment_id: UUID
    plan_version: str
    host: str
    checked_at: datetime.datetime
    routes: list[DeploymentCachePreflightRoute]
    prepared_until: datetime.datetime | Unset = UNSET
    """When the privately prepared responses expire."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        deployment_id = str(self.deployment_id)

        plan_version = self.plan_version

        host = self.host

        checked_at = self.checked_at.isoformat()

        routes = []
        for routes_item_data in self.routes:
            routes_item = routes_item_data.to_dict()
            routes.append(routes_item)

        prepared_until: str | Unset = UNSET
        if not isinstance(self.prepared_until, Unset):
            prepared_until = self.prepared_until.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "deployment_id": deployment_id,
                "plan_version": plan_version,
                "host": host,
                "checked_at": checked_at,
                "routes": routes,
            }
        )
        if prepared_until is not UNSET:
            field_dict["prepared_until"] = prepared_until

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.deployment_cache_preflight_route import DeploymentCachePreflightRoute

        d = dict(src_dict)
        deployment_id = UUID(d.pop("deployment_id"))

        plan_version = d.pop("plan_version")

        host = d.pop("host")

        checked_at = datetime.datetime.fromisoformat(d.pop("checked_at"))

        routes = []
        _routes = d.pop("routes")
        for routes_item_data in _routes:
            routes_item = DeploymentCachePreflightRoute.from_dict(routes_item_data)

            routes.append(routes_item)

        _prepared_until = d.pop("prepared_until", UNSET)
        prepared_until: datetime.datetime | Unset
        if isinstance(_prepared_until, Unset):
            prepared_until = UNSET
        else:
            prepared_until = datetime.datetime.fromisoformat(_prepared_until)

        deployment_cache_preflight = cls(
            deployment_id=deployment_id,
            plan_version=plan_version,
            host=host,
            checked_at=checked_at,
            routes=routes,
            prepared_until=prepared_until,
        )

        deployment_cache_preflight.additional_properties = d
        return deployment_cache_preflight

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
