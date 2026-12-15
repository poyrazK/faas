from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.email_dns_record_type import EmailDNSRecordType, check_email_dns_record_type
from ..types import UNSET, Unset

T = TypeVar("T", bound="EmailDNSRecord")


@_attrs_define
class EmailDNSRecord:
    """A DNS record to publish for a sending domain."""

    name: str
    type_: EmailDNSRecordType
    value: str
    optional: bool | Unset = UNSET
    """Recommended but not checked by verification."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        name = self.name

        type_: str = self.type_

        value = self.value

        optional = self.optional

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "name": name,
                "type": type_,
                "value": value,
            }
        )
        if optional is not UNSET:
            field_dict["optional"] = optional

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        name = d.pop("name")

        type_ = check_email_dns_record_type(d.pop("type"))

        value = d.pop("value")

        optional = d.pop("optional", UNSET)

        email_dns_record = cls(
            name=name,
            type_=type_,
            value=value,
            optional=optional,
        )

        email_dns_record.additional_properties = d
        return email_dns_record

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
