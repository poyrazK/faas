from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="DataAPIMCPSettingsRequest")


@_attrs_define
class DataAPIMCPSettingsRequest:
    """Turns MCP data tools on with a Data API server key, an optional JWT subject and read-only mode."""

    key: str
    """The Data API server key whose SHA-256 is in the app's slot m."""
    subject: str | Unset = UNSET
    read_only: bool | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        key = self.key

        subject = self.subject

        read_only = self.read_only

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "key": key,
            }
        )
        if subject is not UNSET:
            field_dict["subject"] = subject
        if read_only is not UNSET:
            field_dict["read_only"] = read_only

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        key = d.pop("key")

        subject = d.pop("subject", UNSET)

        read_only = d.pop("read_only", UNSET)

        data_apimcp_settings_request = cls(
            key=key,
            subject=subject,
            read_only=read_only,
        )

        data_apimcp_settings_request.additional_properties = d
        return data_apimcp_settings_request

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
