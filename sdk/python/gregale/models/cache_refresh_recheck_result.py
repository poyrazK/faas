from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.cache_saved_check_gateway_result import CacheSavedCheckGatewayResult


T = TypeVar("T", bound="CacheRefreshRecheckResult")


@_attrs_define
class CacheRefreshRecheckResult:
    """Gateway observations for a single route on a refresh receipt."""

    receipt_id: UUID
    host: str
    path: str
    expected_content_version: str
    """The expected version for this single-route inspection."""
    checked_at: datetime.datetime
    gateways: list[CacheSavedCheckGatewayResult]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        receipt_id = str(self.receipt_id)

        host = self.host

        path = self.path

        expected_content_version = self.expected_content_version

        checked_at = self.checked_at.isoformat()

        gateways = []
        for gateways_item_data in self.gateways:
            gateways_item = gateways_item_data.to_dict()
            gateways.append(gateways_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "receipt_id": receipt_id,
                "host": host,
                "path": path,
                "expected_content_version": expected_content_version,
                "checked_at": checked_at,
                "gateways": gateways,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.cache_saved_check_gateway_result import CacheSavedCheckGatewayResult

        d = dict(src_dict)
        receipt_id = UUID(d.pop("receipt_id"))

        host = d.pop("host")

        path = d.pop("path")

        expected_content_version = d.pop("expected_content_version")

        checked_at = datetime.datetime.fromisoformat(d.pop("checked_at"))

        gateways = []
        _gateways = d.pop("gateways")
        for gateways_item_data in _gateways:
            gateways_item = CacheSavedCheckGatewayResult.from_dict(gateways_item_data)

            gateways.append(gateways_item)

        cache_refresh_recheck_result = cls(
            receipt_id=receipt_id,
            host=host,
            path=path,
            expected_content_version=expected_content_version,
            checked_at=checked_at,
            gateways=gateways,
        )

        cache_refresh_recheck_result.additional_properties = d
        return cache_refresh_recheck_result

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
