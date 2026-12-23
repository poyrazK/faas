from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="ReleaseRetentionTarget")


@_attrs_define
class ReleaseRetentionTarget:
    """Release retention target."""

    improvement_bps: int
    """Minimum increase in return rate in basis points."""
    min_accounts: int
    """Minimum eligible accounts in each group."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        improvement_bps = self.improvement_bps

        min_accounts = self.min_accounts

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "improvement_bps": improvement_bps,
                "min_accounts": min_accounts,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        improvement_bps = d.pop("improvement_bps")

        min_accounts = d.pop("min_accounts")

        release_retention_target = cls(
            improvement_bps=improvement_bps,
            min_accounts=min_accounts,
        )

        release_retention_target.additional_properties = d
        return release_retention_target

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
