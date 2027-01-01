from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="ExposeSandboxPortRequest")


@_attrs_define
class ExposeSandboxPortRequest:
    """The port to expose and who can reach it."""

    port: int
    visibility: str | Unset = UNSET
    tcp: bool | Unset = UNSET
    allowed_ips: list[str] | Unset = UNSET
    hostname: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        port = self.port

        visibility = self.visibility

        tcp = self.tcp

        allowed_ips: list[str] | Unset = UNSET
        if not isinstance(self.allowed_ips, Unset):
            allowed_ips = self.allowed_ips

        hostname = self.hostname

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "port": port,
            }
        )
        if visibility is not UNSET:
            field_dict["visibility"] = visibility
        if tcp is not UNSET:
            field_dict["tcp"] = tcp
        if allowed_ips is not UNSET:
            field_dict["allowed_ips"] = allowed_ips
        if hostname is not UNSET:
            field_dict["hostname"] = hostname

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        port = d.pop("port")

        visibility = d.pop("visibility", UNSET)

        tcp = d.pop("tcp", UNSET)

        allowed_ips = cast(list[str], d.pop("allowed_ips", UNSET))

        hostname = d.pop("hostname", UNSET)

        expose_sandbox_port_request = cls(
            port=port,
            visibility=visibility,
            tcp=tcp,
            allowed_ips=allowed_ips,
            hostname=hostname,
        )

        expose_sandbox_port_request.additional_properties = d
        return expose_sandbox_port_request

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
