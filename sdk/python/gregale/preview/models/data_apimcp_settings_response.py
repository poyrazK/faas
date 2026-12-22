from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="DataAPIMCPSettingsResponse")


@_attrs_define
class DataAPIMCPSettingsResponse:
    """MCP data tools settings of a Data API app."""

    app: str
    enabled: bool
    environment: str | Unset = UNSET
    """The stage environment the settings belong to; absent for production."""
    subject: str | Unset = UNSET
    """JWT subject MCP data tools act as; absent for none."""
    read_only: bool | Unset = UNSET
    updated_at: datetime.datetime | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app = self.app

        enabled = self.enabled

        environment = self.environment

        subject = self.subject

        read_only = self.read_only

        updated_at: str | Unset = UNSET
        if not isinstance(self.updated_at, Unset):
            updated_at = self.updated_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app": app,
                "enabled": enabled,
            }
        )
        if environment is not UNSET:
            field_dict["environment"] = environment
        if subject is not UNSET:
            field_dict["subject"] = subject
        if read_only is not UNSET:
            field_dict["read_only"] = read_only
        if updated_at is not UNSET:
            field_dict["updated_at"] = updated_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        app = d.pop("app")

        enabled = d.pop("enabled")

        environment = d.pop("environment", UNSET)

        subject = d.pop("subject", UNSET)

        read_only = d.pop("read_only", UNSET)

        _updated_at = d.pop("updated_at", UNSET)
        updated_at: datetime.datetime | Unset
        if isinstance(_updated_at, Unset):
            updated_at = UNSET
        else:
            updated_at = datetime.datetime.fromisoformat(_updated_at)

        data_apimcp_settings_response = cls(
            app=app,
            enabled=enabled,
            environment=environment,
            subject=subject,
            read_only=read_only,
            updated_at=updated_at,
        )

        data_apimcp_settings_response.additional_properties = d
        return data_apimcp_settings_response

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
