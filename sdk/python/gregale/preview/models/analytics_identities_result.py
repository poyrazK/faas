from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="AnalyticsIdentitiesResult")


@_attrs_define
class AnalyticsIdentitiesResult:
    """A batch's identities by outcome."""

    linked: int
    """Made or changed a link."""
    unchanged: int
    """The link already held."""
    conflict: int
    """The anonymous identifier links to another user and a browser key cannot change it, or the link would merge
    two users."""
    limit: int
    """The user already has 100 anonymous identifiers."""
    invalid: int
    """An identifier is empty or has characters outside printable ASCII."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        linked = self.linked

        unchanged = self.unchanged

        conflict = self.conflict

        limit = self.limit

        invalid = self.invalid

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "linked": linked,
                "unchanged": unchanged,
                "conflict": conflict,
                "limit": limit,
                "invalid": invalid,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        linked = d.pop("linked")

        unchanged = d.pop("unchanged")

        conflict = d.pop("conflict")

        limit = d.pop("limit")

        invalid = d.pop("invalid")

        analytics_identities_result = cls(
            linked=linked,
            unchanged=unchanged,
            conflict=conflict,
            limit=limit,
            invalid=invalid,
        )

        analytics_identities_result.additional_properties = d
        return analytics_identities_result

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
