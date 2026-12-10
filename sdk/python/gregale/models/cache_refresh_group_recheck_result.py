from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.cache_refresh_route_recheck_result import CacheRefreshRouteRecheckResult


T = TypeVar("T", bound="CacheRefreshGroupRecheckResult")


@_attrs_define
class CacheRefreshGroupRecheckResult:
    """Cache observations for every route on a grouped refresh receipt."""

    receipt_id: UUID
    host: str
    expected_content_version: str
    """The version the receipt verified."""
    checked_at: datetime.datetime
    routes: list[CacheRefreshRouteRecheckResult]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        receipt_id = str(self.receipt_id)

        host = self.host

        expected_content_version = self.expected_content_version

        checked_at = self.checked_at.isoformat()

        routes = []
        for routes_item_data in self.routes:
            routes_item = routes_item_data.to_dict()
            routes.append(routes_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "receipt_id": receipt_id,
                "host": host,
                "expected_content_version": expected_content_version,
                "checked_at": checked_at,
                "routes": routes,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.cache_refresh_route_recheck_result import CacheRefreshRouteRecheckResult

        d = dict(src_dict)
        receipt_id = UUID(d.pop("receipt_id"))

        host = d.pop("host")

        expected_content_version = d.pop("expected_content_version")

        checked_at = datetime.datetime.fromisoformat(d.pop("checked_at"))

        routes = []
        _routes = d.pop("routes")
        for routes_item_data in _routes:
            routes_item = CacheRefreshRouteRecheckResult.from_dict(routes_item_data)

            routes.append(routes_item)

        cache_refresh_group_recheck_result = cls(
            receipt_id=receipt_id,
            host=host,
            expected_content_version=expected_content_version,
            checked_at=checked_at,
            routes=routes,
        )

        cache_refresh_group_recheck_result.additional_properties = d
        return cache_refresh_group_recheck_result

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
