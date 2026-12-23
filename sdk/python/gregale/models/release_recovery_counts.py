from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="ReleaseRecoveryCounts")


@_attrs_define
class ReleaseRecoveryCounts:
    """Release recovery counts."""

    recovered: int
    """Fixed cohort members who completed the missed event in the observed window."""
    remaining: int
    """Available members with no matching event in the observed window."""
    unavailable: int
    """Members removed since capture."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        recovered = self.recovered

        remaining = self.remaining

        unavailable = self.unavailable

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "recovered": recovered,
                "remaining": remaining,
                "unavailable": unavailable,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        recovered = d.pop("recovered")

        remaining = d.pop("remaining")

        unavailable = d.pop("unavailable")

        release_recovery_counts = cls(
            recovered=recovered,
            remaining=remaining,
            unavailable=unavailable,
        )

        release_recovery_counts.additional_properties = d
        return release_recovery_counts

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
