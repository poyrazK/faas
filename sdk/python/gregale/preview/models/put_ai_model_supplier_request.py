from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="PutAIModelSupplierRequest")


@_attrs_define
class PutAIModelSupplierRequest:
    """A supplier to store."""

    origin: str
    """HTTPS origin of the OpenAI-compatible API, without /v1."""
    resale_approval: str
    daily_cost_limit_millicents: int
    enabled: bool
    api_key: str | Unset = UNSET
    """New key; omit to keep the stored one."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        origin = self.origin

        resale_approval = self.resale_approval

        daily_cost_limit_millicents = self.daily_cost_limit_millicents

        enabled = self.enabled

        api_key = self.api_key

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "origin": origin,
                "resale_approval": resale_approval,
                "daily_cost_limit_millicents": daily_cost_limit_millicents,
                "enabled": enabled,
            }
        )
        if api_key is not UNSET:
            field_dict["api_key"] = api_key

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        origin = d.pop("origin")

        resale_approval = d.pop("resale_approval")

        daily_cost_limit_millicents = d.pop("daily_cost_limit_millicents")

        enabled = d.pop("enabled")

        api_key = d.pop("api_key", UNSET)

        put_ai_model_supplier_request = cls(
            origin=origin,
            resale_approval=resale_approval,
            daily_cost_limit_millicents=daily_cost_limit_millicents,
            enabled=enabled,
            api_key=api_key,
        )

        put_ai_model_supplier_request.additional_properties = d
        return put_ai_model_supplier_request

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
