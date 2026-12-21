from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="ReleaseRecoveryAccount")


@_attrs_define
class ReleaseRecoveryAccount:
    """Release recovery account."""

    customer_id: UUID
    name: str | Unset = UNSET
    external_ref: str | Unset = UNSET
    recovered_at: datetime.datetime | Unset = UNSET
    """First completion matching the missed step during the observed window."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        customer_id = str(self.customer_id)

        name = self.name

        external_ref = self.external_ref

        recovered_at: str | Unset = UNSET
        if not isinstance(self.recovered_at, Unset):
            recovered_at = self.recovered_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "customer_id": customer_id,
            }
        )
        if name is not UNSET:
            field_dict["name"] = name
        if external_ref is not UNSET:
            field_dict["external_ref"] = external_ref
        if recovered_at is not UNSET:
            field_dict["recovered_at"] = recovered_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        customer_id = UUID(d.pop("customer_id"))

        name = d.pop("name", UNSET)

        external_ref = d.pop("external_ref", UNSET)

        _recovered_at = d.pop("recovered_at", UNSET)
        recovered_at: datetime.datetime | Unset
        if isinstance(_recovered_at, Unset):
            recovered_at = UNSET
        else:
            recovered_at = datetime.datetime.fromisoformat(_recovered_at)

        release_recovery_account = cls(
            customer_id=customer_id,
            name=name,
            external_ref=external_ref,
            recovered_at=recovered_at,
        )

        release_recovery_account.additional_properties = d
        return release_recovery_account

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
