from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="CacheSavedCheckVersionConfirmation")


@_attrs_define
class CacheSavedCheckVersionConfirmation:
    """Identifies the saved check and expected version the caller reviewed."""

    check_id: UUID
    expected_content_version: str
    """The expected version shown on the existing check. An empty value represents an unset version."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        check_id = str(self.check_id)

        expected_content_version = self.expected_content_version

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "check_id": check_id,
                "expected_content_version": expected_content_version,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        check_id = UUID(d.pop("check_id"))

        expected_content_version = d.pop("expected_content_version")

        cache_saved_check_version_confirmation = cls(
            check_id=check_id,
            expected_content_version=expected_content_version,
        )

        cache_saved_check_version_confirmation.additional_properties = d
        return cache_saved_check_version_confirmation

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
