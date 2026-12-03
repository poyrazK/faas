from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.cache_inspect_result import CacheInspectResult


T = TypeVar("T", bound="CacheSavedCheckGatewayResult")


@_attrs_define
class CacheSavedCheckGatewayResult:
    """The response from one gateway or its unavailable status."""

    checked_at: datetime.datetime
    """When Gregale recorded this gateway observation."""
    responded: bool
    """Whether the gateway returned a valid inspection response."""
    result: CacheInspectResult
    """Cache state and metadata from a gateway’s anonymous GET variant."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        checked_at = self.checked_at.isoformat()

        responded = self.responded

        result = self.result.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "checked_at": checked_at,
                "responded": responded,
                "result": result,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.cache_inspect_result import CacheInspectResult

        d = dict(src_dict)
        checked_at = datetime.datetime.fromisoformat(d.pop("checked_at"))

        responded = d.pop("responded")

        result = CacheInspectResult.from_dict(d.pop("result"))

        cache_saved_check_gateway_result = cls(
            checked_at=checked_at,
            responded=responded,
            result=result,
        )

        cache_saved_check_gateway_result.additional_properties = d
        return cache_saved_check_gateway_result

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
