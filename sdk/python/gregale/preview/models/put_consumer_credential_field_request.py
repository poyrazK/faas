from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.put_consumer_credential_field_request_delivery import (
    PutConsumerCredentialFieldRequestDelivery,
    check_put_consumer_credential_field_request_delivery,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="PutConsumerCredentialFieldRequest")


@_attrs_define
class PutConsumerCredentialFieldRequest:
    """Declares or changes one upstream credential field."""

    label: str
    help_url: str | Unset = UNSET
    pattern: str | Unset = UNSET
    required: bool | Unset = UNSET
    """Whether consumers must set the field; defaults to true."""
    delivery: PutConsumerCredentialFieldRequestDelivery | Unset = UNSET
    """How the app receives the value; defaults to header."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        label = self.label

        help_url = self.help_url

        pattern = self.pattern

        required = self.required

        delivery: str | Unset = UNSET
        if not isinstance(self.delivery, Unset):
            delivery = self.delivery

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "label": label,
            }
        )
        if help_url is not UNSET:
            field_dict["help_url"] = help_url
        if pattern is not UNSET:
            field_dict["pattern"] = pattern
        if required is not UNSET:
            field_dict["required"] = required
        if delivery is not UNSET:
            field_dict["delivery"] = delivery

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        label = d.pop("label")

        help_url = d.pop("help_url", UNSET)

        pattern = d.pop("pattern", UNSET)

        required = d.pop("required", UNSET)

        _delivery = d.pop("delivery", UNSET)
        delivery: PutConsumerCredentialFieldRequestDelivery | Unset
        if isinstance(_delivery, Unset):
            delivery = UNSET
        else:
            delivery = check_put_consumer_credential_field_request_delivery(_delivery)

        put_consumer_credential_field_request = cls(
            label=label,
            help_url=help_url,
            pattern=pattern,
            required=required,
            delivery=delivery,
        )

        put_consumer_credential_field_request.additional_properties = d
        return put_consumer_credential_field_request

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
