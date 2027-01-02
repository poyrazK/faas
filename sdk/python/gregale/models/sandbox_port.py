from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="SandboxPort")


@_attrs_define
class SandboxPort:
    """An exposed sandbox port and its preview URL. A single read of a private port includes a short-lived preview token."""

    port: int
    visibility: str
    url: str
    created_at: datetime.datetime
    preview_token: str | Unset = UNSET
    preview_token_expires_at: datetime.datetime | Unset = UNSET
    tcp_public_port: int | Unset = UNSET
    tcp_address: str | Unset = UNSET
    allowed_ips: list[str] | Unset = UNSET
    hostname: str | Unset = UNSET
    custom_urls: list[str] | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        port = self.port

        visibility = self.visibility

        url = self.url

        created_at = self.created_at.isoformat()

        preview_token = self.preview_token

        preview_token_expires_at: str | Unset = UNSET
        if not isinstance(self.preview_token_expires_at, Unset):
            preview_token_expires_at = self.preview_token_expires_at.isoformat()

        tcp_public_port = self.tcp_public_port

        tcp_address = self.tcp_address

        allowed_ips: list[str] | Unset = UNSET
        if not isinstance(self.allowed_ips, Unset):
            allowed_ips = self.allowed_ips

        hostname = self.hostname

        custom_urls: list[str] | Unset = UNSET
        if not isinstance(self.custom_urls, Unset):
            custom_urls = self.custom_urls

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "port": port,
                "visibility": visibility,
                "url": url,
                "created_at": created_at,
            }
        )
        if preview_token is not UNSET:
            field_dict["preview_token"] = preview_token
        if preview_token_expires_at is not UNSET:
            field_dict["preview_token_expires_at"] = preview_token_expires_at
        if tcp_public_port is not UNSET:
            field_dict["tcp_public_port"] = tcp_public_port
        if tcp_address is not UNSET:
            field_dict["tcp_address"] = tcp_address
        if allowed_ips is not UNSET:
            field_dict["allowed_ips"] = allowed_ips
        if hostname is not UNSET:
            field_dict["hostname"] = hostname
        if custom_urls is not UNSET:
            field_dict["custom_urls"] = custom_urls

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        port = d.pop("port")

        visibility = d.pop("visibility")

        url = d.pop("url")

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        preview_token = d.pop("preview_token", UNSET)

        _preview_token_expires_at = d.pop("preview_token_expires_at", UNSET)
        preview_token_expires_at: datetime.datetime | Unset
        if isinstance(_preview_token_expires_at, Unset):
            preview_token_expires_at = UNSET
        else:
            preview_token_expires_at = datetime.datetime.fromisoformat(_preview_token_expires_at)

        tcp_public_port = d.pop("tcp_public_port", UNSET)

        tcp_address = d.pop("tcp_address", UNSET)

        allowed_ips = cast(list[str], d.pop("allowed_ips", UNSET))

        hostname = d.pop("hostname", UNSET)

        custom_urls = cast(list[str], d.pop("custom_urls", UNSET))

        sandbox_port = cls(
            port=port,
            visibility=visibility,
            url=url,
            created_at=created_at,
            preview_token=preview_token,
            preview_token_expires_at=preview_token_expires_at,
            tcp_public_port=tcp_public_port,
            tcp_address=tcp_address,
            allowed_ips=allowed_ips,
            hostname=hostname,
            custom_urls=custom_urls,
        )

        sandbox_port.additional_properties = d
        return sandbox_port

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
