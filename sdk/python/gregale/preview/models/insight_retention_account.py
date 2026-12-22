from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="InsightRetentionAccount")


@_attrs_define
class InsightRetentionAccount:
    """Insight retention account."""

    customer_id: UUID
    first_at: datetime.datetime
    period_from: datetime.datetime
    """Inclusive start of this account's return period."""
    period_until: datetime.datetime
    """Exclusive end of this account's return period."""
    name: str | Unset = UNSET
    external_ref: str | Unset = UNSET
    return_at: datetime.datetime | Unset = UNSET
    """Earliest qualifying return in the completed period."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        customer_id = str(self.customer_id)

        first_at = self.first_at.isoformat()

        period_from = self.period_from.isoformat()

        period_until = self.period_until.isoformat()

        name = self.name

        external_ref = self.external_ref

        return_at: str | Unset = UNSET
        if not isinstance(self.return_at, Unset):
            return_at = self.return_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "customer_id": customer_id,
                "first_at": first_at,
                "period_from": period_from,
                "period_until": period_until,
            }
        )
        if name is not UNSET:
            field_dict["name"] = name
        if external_ref is not UNSET:
            field_dict["external_ref"] = external_ref
        if return_at is not UNSET:
            field_dict["return_at"] = return_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        customer_id = UUID(d.pop("customer_id"))

        first_at = datetime.datetime.fromisoformat(d.pop("first_at"))

        period_from = datetime.datetime.fromisoformat(d.pop("period_from"))

        period_until = datetime.datetime.fromisoformat(d.pop("period_until"))

        name = d.pop("name", UNSET)

        external_ref = d.pop("external_ref", UNSET)

        _return_at = d.pop("return_at", UNSET)
        return_at: datetime.datetime | Unset
        if isinstance(_return_at, Unset):
            return_at = UNSET
        else:
            return_at = datetime.datetime.fromisoformat(_return_at)

        insight_retention_account = cls(
            customer_id=customer_id,
            first_at=first_at,
            period_from=period_from,
            period_until=period_until,
            name=name,
            external_ref=external_ref,
            return_at=return_at,
        )

        insight_retention_account.additional_properties = d
        return insight_retention_account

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
