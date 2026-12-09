from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.consumer_credential_field_delivery import (
    ConsumerCredentialFieldDelivery,
    check_consumer_credential_field_delivery,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="ConsumerCredentialField")


@_attrs_define
class ConsumerCredentialField:
    """An upstream credential an app's consumers supply."""

    name: str
    """Field name; also the header suffix (Gregale-Credential-<Name>) in header delivery. `ticket` is reserved."""
    label: str
    """What the hosted page shows the consumer for this field."""
    required: bool
    """Whether the gateway refuses a call before waking the app when the consumer has not set it."""
    delivery: ConsumerCredentialFieldDelivery
    """header sends the value as a request header; fetch lets the app read it from the in-VM endpoint with the
    request's ticket."""
    help_url: str | Unset = UNSET
    """An https link explaining where a consumer gets the value."""
    pattern: str | Unset = UNSET
    """An optional RE2 pattern every value must match."""
    created_at: datetime.datetime | Unset = UNSET
    updated_at: datetime.datetime | Unset = UNSET
    set_count: int | Unset = UNSET
    """How many consumers have set a value for the field."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        name = self.name

        label = self.label

        required = self.required

        delivery: str = self.delivery

        help_url = self.help_url

        pattern = self.pattern

        created_at: str | Unset = UNSET
        if not isinstance(self.created_at, Unset):
            created_at = self.created_at.isoformat()

        updated_at: str | Unset = UNSET
        if not isinstance(self.updated_at, Unset):
            updated_at = self.updated_at.isoformat()

        set_count = self.set_count

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "name": name,
                "label": label,
                "required": required,
                "delivery": delivery,
            }
        )
        if help_url is not UNSET:
            field_dict["help_url"] = help_url
        if pattern is not UNSET:
            field_dict["pattern"] = pattern
        if created_at is not UNSET:
            field_dict["created_at"] = created_at
        if updated_at is not UNSET:
            field_dict["updated_at"] = updated_at
        if set_count is not UNSET:
            field_dict["set_count"] = set_count

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        name = d.pop("name")

        label = d.pop("label")

        required = d.pop("required")

        delivery = check_consumer_credential_field_delivery(d.pop("delivery"))

        help_url = d.pop("help_url", UNSET)

        pattern = d.pop("pattern", UNSET)

        _created_at = d.pop("created_at", UNSET)
        created_at: datetime.datetime | Unset
        if isinstance(_created_at, Unset):
            created_at = UNSET
        else:
            created_at = datetime.datetime.fromisoformat(_created_at)

        _updated_at = d.pop("updated_at", UNSET)
        updated_at: datetime.datetime | Unset
        if isinstance(_updated_at, Unset):
            updated_at = UNSET
        else:
            updated_at = datetime.datetime.fromisoformat(_updated_at)

        set_count = d.pop("set_count", UNSET)

        consumer_credential_field = cls(
            name=name,
            label=label,
            required=required,
            delivery=delivery,
            help_url=help_url,
            pattern=pattern,
            created_at=created_at,
            updated_at=updated_at,
            set_count=set_count,
        )

        consumer_credential_field.additional_properties = d
        return consumer_credential_field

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
