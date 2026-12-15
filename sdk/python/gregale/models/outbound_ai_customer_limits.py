from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.outbound_ai_customer_limit import OutboundAICustomerLimit


T = TypeVar("T", bound="OutboundAICustomerLimits")


@_attrs_define
class OutboundAICustomerLimits:
    """An integration's per-customer AI limits by customer name, with the defaults they replace."""

    customer_daily_token_limit: int | None
    """The integration's token limit for customers without their own; null when unlimited."""
    customer_daily_cost_limit_millicents: int | None
    """The integration's cost limit for customers without their own; null when unlimited."""
    limits: list[OutboundAICustomerLimit]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        customer_daily_token_limit: int | None
        customer_daily_token_limit = self.customer_daily_token_limit

        customer_daily_cost_limit_millicents: int | None
        customer_daily_cost_limit_millicents = self.customer_daily_cost_limit_millicents

        limits = []
        for limits_item_data in self.limits:
            limits_item = limits_item_data.to_dict()
            limits.append(limits_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "customer_daily_token_limit": customer_daily_token_limit,
                "customer_daily_cost_limit_millicents": customer_daily_cost_limit_millicents,
                "limits": limits,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.outbound_ai_customer_limit import OutboundAICustomerLimit

        d = dict(src_dict)

        def _parse_customer_daily_token_limit(data: object) -> int | None:
            if data is None:
                return data
            return cast(int | None, data)

        customer_daily_token_limit = _parse_customer_daily_token_limit(d.pop("customer_daily_token_limit"))

        def _parse_customer_daily_cost_limit_millicents(data: object) -> int | None:
            if data is None:
                return data
            return cast(int | None, data)

        customer_daily_cost_limit_millicents = _parse_customer_daily_cost_limit_millicents(
            d.pop("customer_daily_cost_limit_millicents")
        )

        limits = []
        _limits = d.pop("limits")
        for limits_item_data in _limits:
            limits_item = OutboundAICustomerLimit.from_dict(limits_item_data)

            limits.append(limits_item)

        outbound_ai_customer_limits = cls(
            customer_daily_token_limit=customer_daily_token_limit,
            customer_daily_cost_limit_millicents=customer_daily_cost_limit_millicents,
            limits=limits,
        )

        outbound_ai_customer_limits.additional_properties = d
        return outbound_ai_customer_limits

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
