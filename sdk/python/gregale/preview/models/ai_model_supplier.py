from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="AIModelSupplier")


@_attrs_define
class AIModelSupplier:
    """A host whose models Gregale resells."""

    id: UUID
    name: str
    origin: str
    key_configured: bool
    resale_approval: str
    """Reference to the written resale approval."""
    daily_cost_limit_millicents: int
    spent_today_millicents: int
    enabled: bool
    updated_at: datetime.datetime
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        name = self.name

        origin = self.origin

        key_configured = self.key_configured

        resale_approval = self.resale_approval

        daily_cost_limit_millicents = self.daily_cost_limit_millicents

        spent_today_millicents = self.spent_today_millicents

        enabled = self.enabled

        updated_at = self.updated_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "name": name,
                "origin": origin,
                "key_configured": key_configured,
                "resale_approval": resale_approval,
                "daily_cost_limit_millicents": daily_cost_limit_millicents,
                "spent_today_millicents": spent_today_millicents,
                "enabled": enabled,
                "updated_at": updated_at,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        id = UUID(d.pop("id"))

        name = d.pop("name")

        origin = d.pop("origin")

        key_configured = d.pop("key_configured")

        resale_approval = d.pop("resale_approval")

        daily_cost_limit_millicents = d.pop("daily_cost_limit_millicents")

        spent_today_millicents = d.pop("spent_today_millicents")

        enabled = d.pop("enabled")

        updated_at = datetime.datetime.fromisoformat(d.pop("updated_at"))

        ai_model_supplier = cls(
            id=id,
            name=name,
            origin=origin,
            key_configured=key_configured,
            resale_approval=resale_approval,
            daily_cost_limit_millicents=daily_cost_limit_millicents,
            spent_today_millicents=spent_today_millicents,
            enabled=enabled,
            updated_at=updated_at,
        )

        ai_model_supplier.additional_properties = d
        return ai_model_supplier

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
