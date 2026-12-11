from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.cache_inspect_result import CacheInspectResult
    from ..models.cache_saved_check_gateway_result import CacheSavedCheckGatewayResult


T = TypeVar("T", bound="CacheSavedCheckRun")


@_attrs_define
class CacheSavedCheckRun:
    """The result of one inspection of a saved URL, including its expected version."""

    checked_at: datetime.datetime
    """When the inspection started."""
    result: CacheInspectResult | Unset = UNSET
    """Cache state and metadata from a gateway’s anonymous GET variant."""
    needs_update: bool | Unset = UNSET
    """The saved hostname or rule is no longer valid."""
    detail: str | Unset = UNSET
    """Why the inspection could not complete."""
    gateways: list[CacheSavedCheckGatewayResult] | Unset = UNSET
    """Observations in serving gateway roster order for an all-gateway run."""
    expected_content_version: str | Unset = UNSET
    """The expected version when this inspection started, when configured."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        checked_at = self.checked_at.isoformat()

        result: dict[str, Any] | Unset = UNSET
        if not isinstance(self.result, Unset):
            result = self.result.to_dict()

        needs_update = self.needs_update

        detail = self.detail

        gateways: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.gateways, Unset):
            gateways = []
            for gateways_item_data in self.gateways:
                gateways_item = gateways_item_data.to_dict()
                gateways.append(gateways_item)

        expected_content_version = self.expected_content_version

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "checked_at": checked_at,
            }
        )
        if result is not UNSET:
            field_dict["result"] = result
        if needs_update is not UNSET:
            field_dict["needs_update"] = needs_update
        if detail is not UNSET:
            field_dict["detail"] = detail
        if gateways is not UNSET:
            field_dict["gateways"] = gateways
        if expected_content_version is not UNSET:
            field_dict["expected_content_version"] = expected_content_version

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.cache_inspect_result import CacheInspectResult
        from ..models.cache_saved_check_gateway_result import CacheSavedCheckGatewayResult

        d = dict(src_dict)
        checked_at = datetime.datetime.fromisoformat(d.pop("checked_at"))

        _result = d.pop("result", UNSET)
        result: CacheInspectResult | Unset
        if isinstance(_result, Unset):
            result = UNSET
        else:
            result = CacheInspectResult.from_dict(_result)

        needs_update = d.pop("needs_update", UNSET)

        detail = d.pop("detail", UNSET)

        _gateways = d.pop("gateways", UNSET)
        gateways: list[CacheSavedCheckGatewayResult] | Unset = UNSET
        if _gateways is not UNSET:
            gateways = []
            for gateways_item_data in _gateways:
                gateways_item = CacheSavedCheckGatewayResult.from_dict(gateways_item_data)

                gateways.append(gateways_item)

        expected_content_version = d.pop("expected_content_version", UNSET)

        cache_saved_check_run = cls(
            checked_at=checked_at,
            result=result,
            needs_update=needs_update,
            detail=detail,
            gateways=gateways,
            expected_content_version=expected_content_version,
        )

        cache_saved_check_run.additional_properties = d
        return cache_saved_check_run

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
