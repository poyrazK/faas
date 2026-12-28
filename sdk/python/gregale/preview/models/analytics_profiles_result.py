from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="AnalyticsProfilesResult")


@_attrs_define
class AnalyticsProfilesResult:
    """A batch's profile changes by outcome."""

    updated: int
    """Profiles written."""
    unknown_subject: int
    """A browser key, in a profile change or an identity's properties, named a subject with no profile that links
    to no user with one."""
    limit: int
    """The environment already keeps as many profiles as its plan allows (Hobby 1,000, Pro 50,000, Scale 500,000)."""
    invalid: int
    """A subject, key or value is malformed, or the change sets and removes nothing."""
    dropped_keys: int
    """Values left out because the profile already holds 10 keys or the environment 50 distinct keys."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        updated = self.updated

        unknown_subject = self.unknown_subject

        limit = self.limit

        invalid = self.invalid

        dropped_keys = self.dropped_keys

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "updated": updated,
                "unknown_subject": unknown_subject,
                "limit": limit,
                "invalid": invalid,
                "dropped_keys": dropped_keys,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        updated = d.pop("updated")

        unknown_subject = d.pop("unknown_subject")

        limit = d.pop("limit")

        invalid = d.pop("invalid")

        dropped_keys = d.pop("dropped_keys")

        analytics_profiles_result = cls(
            updated=updated,
            unknown_subject=unknown_subject,
            limit=limit,
            invalid=invalid,
            dropped_keys=dropped_keys,
        )

        analytics_profiles_result.additional_properties = d
        return analytics_profiles_result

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
