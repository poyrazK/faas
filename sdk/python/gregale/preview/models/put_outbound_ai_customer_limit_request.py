from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="PutOutboundAICustomerLimitRequest")


@_attrs_define
class PutOutboundAICustomerLimitRequest:
    """One customer's own UTC-day AI limits; at least one is required, and a null one keeps the integration's."""

    daily_token_limit: int | None | Unset = UNSET
    daily_cost_limit_millicents: int | None | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        daily_token_limit: int | None | Unset
        if isinstance(self.daily_token_limit, Unset):
            daily_token_limit = UNSET
        else:
            daily_token_limit = self.daily_token_limit

        daily_cost_limit_millicents: int | None | Unset
        if isinstance(self.daily_cost_limit_millicents, Unset):
            daily_cost_limit_millicents = UNSET
        else:
            daily_cost_limit_millicents = self.daily_cost_limit_millicents

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update({})
        if daily_token_limit is not UNSET:
            field_dict["daily_token_limit"] = daily_token_limit
        if daily_cost_limit_millicents is not UNSET:
            field_dict["daily_cost_limit_millicents"] = daily_cost_limit_millicents

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)

        def _parse_daily_token_limit(data: object) -> int | None | Unset:
            if data is None:
                return data
            if isinstance(data, Unset):
                return data
            return cast(int | None | Unset, data)

        daily_token_limit = _parse_daily_token_limit(d.pop("daily_token_limit", UNSET))

        def _parse_daily_cost_limit_millicents(data: object) -> int | None | Unset:
            if data is None:
                return data
            if isinstance(data, Unset):
                return data
            return cast(int | None | Unset, data)

        daily_cost_limit_millicents = _parse_daily_cost_limit_millicents(d.pop("daily_cost_limit_millicents", UNSET))

        put_outbound_ai_customer_limit_request = cls(
            daily_token_limit=daily_token_limit,
            daily_cost_limit_millicents=daily_cost_limit_millicents,
        )

        put_outbound_ai_customer_limit_request.additional_properties = d
        return put_outbound_ai_customer_limit_request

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
