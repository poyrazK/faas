from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.cache_saved_check_gateway_result import CacheSavedCheckGatewayResult


T = TypeVar("T", bound="CacheRefreshRouteRecheckResult")


@_attrs_define
class CacheRefreshRouteRecheckResult:
    """Gateway observations or a validation problem for one route in the group."""

    path: str
    gateways: list[CacheSavedCheckGatewayResult] | Unset = UNSET
    detail: str | Unset = UNSET
    """Why Gregale could not check this route when gateway observations are absent."""
    retryable: bool | Unset = UNSET
    """Whether a temporary failure prevented this route from being checked."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        path = self.path

        gateways: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.gateways, Unset):
            gateways = []
            for gateways_item_data in self.gateways:
                gateways_item = gateways_item_data.to_dict()
                gateways.append(gateways_item)

        detail = self.detail

        retryable = self.retryable

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "path": path,
            }
        )
        if gateways is not UNSET:
            field_dict["gateways"] = gateways
        if detail is not UNSET:
            field_dict["detail"] = detail
        if retryable is not UNSET:
            field_dict["retryable"] = retryable

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.cache_saved_check_gateway_result import CacheSavedCheckGatewayResult

        d = dict(src_dict)
        path = d.pop("path")

        _gateways = d.pop("gateways", UNSET)
        gateways: list[CacheSavedCheckGatewayResult] | Unset = UNSET
        if _gateways is not UNSET:
            gateways = []
            for gateways_item_data in _gateways:
                gateways_item = CacheSavedCheckGatewayResult.from_dict(gateways_item_data)

                gateways.append(gateways_item)

        detail = d.pop("detail", UNSET)

        retryable = d.pop("retryable", UNSET)

        cache_refresh_route_recheck_result = cls(
            path=path,
            gateways=gateways,
            detail=detail,
            retryable=retryable,
        )

        cache_refresh_route_recheck_result.additional_properties = d
        return cache_refresh_route_recheck_result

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
