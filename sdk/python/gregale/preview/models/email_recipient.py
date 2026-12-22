from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.email_recipient_status import EmailRecipientStatus, check_email_recipient_status
from ..types import UNSET, Unset

T = TypeVar("T", bound="EmailRecipient")


@_attrs_define
class EmailRecipient:
    """One recipient's delivery state."""

    id: str
    address: str
    status: EmailRecipientStatus
    """Delivery status."""
    attempts: int
    updated_at: datetime.datetime
    code: str | Unset = UNSET
    """Machine status code, for example dsn_5.1.1 or smtp_450."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = self.id

        address = self.address

        status: str = self.status

        attempts = self.attempts

        updated_at = self.updated_at.isoformat()

        code = self.code

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "address": address,
                "status": status,
                "attempts": attempts,
                "updated_at": updated_at,
            }
        )
        if code is not UNSET:
            field_dict["code"] = code

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        id = d.pop("id")

        address = d.pop("address")

        status = check_email_recipient_status(d.pop("status"))

        attempts = d.pop("attempts")

        updated_at = datetime.datetime.fromisoformat(d.pop("updated_at"))

        code = d.pop("code", UNSET)

        email_recipient = cls(
            id=id,
            address=address,
            status=status,
            attempts=attempts,
            updated_at=updated_at,
            code=code,
        )

        email_recipient.additional_properties = d
        return email_recipient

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
