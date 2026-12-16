from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="OutboundAICustomerLimit")


@_attrs_define
class OutboundAICustomerLimit:
    """One customer's own UTC-day AI limits on an integration; a null limit keeps the integration's for that kind."""

    platform_tenant_id: UUID
    external_ref: str
    name: str
    daily_token_limit: int | None
    daily_cost_limit_millicents: int | None
    updated_at: datetime.datetime
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        platform_tenant_id = str(self.platform_tenant_id)

        external_ref = self.external_ref

        name = self.name

        daily_token_limit: int | None
        daily_token_limit = self.daily_token_limit

        daily_cost_limit_millicents: int | None
        daily_cost_limit_millicents = self.daily_cost_limit_millicents

        updated_at = self.updated_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "platform_tenant_id": platform_tenant_id,
                "external_ref": external_ref,
                "name": name,
                "daily_token_limit": daily_token_limit,
                "daily_cost_limit_millicents": daily_cost_limit_millicents,
                "updated_at": updated_at,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        platform_tenant_id = UUID(d.pop("platform_tenant_id"))

        external_ref = d.pop("external_ref")

        name = d.pop("name")

        def _parse_daily_token_limit(data: object) -> int | None:
            if data is None:
                return data
            return cast(int | None, data)

        daily_token_limit = _parse_daily_token_limit(d.pop("daily_token_limit"))

        def _parse_daily_cost_limit_millicents(data: object) -> int | None:
            if data is None:
                return data
            return cast(int | None, data)

        daily_cost_limit_millicents = _parse_daily_cost_limit_millicents(d.pop("daily_cost_limit_millicents"))

        updated_at = datetime.datetime.fromisoformat(d.pop("updated_at"))

        outbound_ai_customer_limit = cls(
            platform_tenant_id=platform_tenant_id,
            external_ref=external_ref,
            name=name,
            daily_token_limit=daily_token_limit,
            daily_cost_limit_millicents=daily_cost_limit_millicents,
            updated_at=updated_at,
        )

        outbound_ai_customer_limit.additional_properties = d
        return outbound_ai_customer_limit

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
