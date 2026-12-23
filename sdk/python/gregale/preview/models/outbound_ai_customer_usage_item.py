from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="OutboundAICustomerUsageItem")


@_attrs_define
class OutboundAICustomerUsageItem:
    """One customer's UTC-day AI usage on an integration; tokens is input plus output. external_ref and name are empty for
    a customer deleted since.

    """

    platform_tenant_id: UUID
    external_ref: str
    name: str
    requests: int
    error_requests: int
    input_tokens: int
    output_tokens: int
    cached_input_tokens: int
    """Part of input_tokens read from the provider's prompt cache."""
    cache_write_tokens: int
    """Part of input_tokens written to the provider's prompt cache."""
    tokens: int
    cost_millicents: int
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        platform_tenant_id = str(self.platform_tenant_id)

        external_ref = self.external_ref

        name = self.name

        requests = self.requests

        error_requests = self.error_requests

        input_tokens = self.input_tokens

        output_tokens = self.output_tokens

        cached_input_tokens = self.cached_input_tokens

        cache_write_tokens = self.cache_write_tokens

        tokens = self.tokens

        cost_millicents = self.cost_millicents

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "platform_tenant_id": platform_tenant_id,
                "external_ref": external_ref,
                "name": name,
                "requests": requests,
                "error_requests": error_requests,
                "input_tokens": input_tokens,
                "output_tokens": output_tokens,
                "cached_input_tokens": cached_input_tokens,
                "cache_write_tokens": cache_write_tokens,
                "tokens": tokens,
                "cost_millicents": cost_millicents,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        platform_tenant_id = UUID(d.pop("platform_tenant_id"))

        external_ref = d.pop("external_ref")

        name = d.pop("name")

        requests = d.pop("requests")

        error_requests = d.pop("error_requests")

        input_tokens = d.pop("input_tokens")

        output_tokens = d.pop("output_tokens")

        cached_input_tokens = d.pop("cached_input_tokens")

        cache_write_tokens = d.pop("cache_write_tokens")

        tokens = d.pop("tokens")

        cost_millicents = d.pop("cost_millicents")

        outbound_ai_customer_usage_item = cls(
            platform_tenant_id=platform_tenant_id,
            external_ref=external_ref,
            name=name,
            requests=requests,
            error_requests=error_requests,
            input_tokens=input_tokens,
            output_tokens=output_tokens,
            cached_input_tokens=cached_input_tokens,
            cache_write_tokens=cache_write_tokens,
            tokens=tokens,
            cost_millicents=cost_millicents,
        )

        outbound_ai_customer_usage_item.additional_properties = d
        return outbound_ai_customer_usage_item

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
