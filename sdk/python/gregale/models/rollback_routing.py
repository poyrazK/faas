from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="RollbackRouting")


@_attrs_define
class RollbackRouting:
    """Gateway acknowledgement of one routing generation."""

    generation: int
    status: str
    """ One of awaiting_gateways, applied, expired or superseded. """
    expected_gateways: int
    acknowledged_gateways: int
    applied_at: datetime.datetime | Unset = UNSET
    """ When all expected gateways confirmed the split. """
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        generation = self.generation

        status = self.status

        expected_gateways = self.expected_gateways

        acknowledged_gateways = self.acknowledged_gateways

        applied_at: str | Unset = UNSET
        if not isinstance(self.applied_at, Unset):
            applied_at = self.applied_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "generation": generation,
                "status": status,
                "expected_gateways": expected_gateways,
                "acknowledged_gateways": acknowledged_gateways,
            }
        )
        if applied_at is not UNSET:
            field_dict["applied_at"] = applied_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        generation = d.pop("generation")

        status = d.pop("status")

        expected_gateways = d.pop("expected_gateways")

        acknowledged_gateways = d.pop("acknowledged_gateways")

        _applied_at = d.pop("applied_at", UNSET)
        applied_at: datetime.datetime | Unset
        if isinstance(_applied_at, Unset):
            applied_at = UNSET
        else:
            applied_at = datetime.datetime.fromisoformat(_applied_at)

        rollback_routing = cls(
            generation=generation,
            status=status,
            expected_gateways=expected_gateways,
            acknowledged_gateways=acknowledged_gateways,
            applied_at=applied_at,
        )

        rollback_routing.additional_properties = d
        return rollback_routing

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
