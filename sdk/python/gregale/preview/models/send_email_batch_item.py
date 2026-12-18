from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.send_email_request_headers import SendEmailRequestHeaders


T = TypeVar("T", bound="SendEmailBatchItem")


@_attrs_define
class SendEmailBatchItem:
    """One message of a batch, with its own idempotency key."""

    from_: str
    """Sender address on a verified domain; a display name is allowed."""
    to: list[str]
    subject: str
    text: str
    idempotency_key: str
    """Unique within the batch; a retry with the same key returns the first message."""
    html: str | Unset = UNSET
    headers: SendEmailRequestHeaders | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        from_ = self.from_

        to = self.to

        subject = self.subject

        text = self.text

        idempotency_key = self.idempotency_key

        html = self.html

        headers: dict[str, Any] | Unset = UNSET
        if not isinstance(self.headers, Unset):
            headers = self.headers.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "from": from_,
                "to": to,
                "subject": subject,
                "text": text,
                "idempotency_key": idempotency_key,
            }
        )
        if html is not UNSET:
            field_dict["html"] = html
        if headers is not UNSET:
            field_dict["headers"] = headers

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.send_email_request_headers import SendEmailRequestHeaders

        d = dict(src_dict)
        from_ = d.pop("from")

        to = cast(list[str], d.pop("to"))

        subject = d.pop("subject")

        text = d.pop("text")

        idempotency_key = d.pop("idempotency_key")

        html = d.pop("html", UNSET)

        _headers = d.pop("headers", UNSET)
        headers: SendEmailRequestHeaders | Unset
        if isinstance(_headers, Unset):
            headers = UNSET
        else:
            headers = SendEmailRequestHeaders.from_dict(_headers)

        send_email_batch_item = cls(
            from_=from_,
            to=to,
            subject=subject,
            text=text,
            idempotency_key=idempotency_key,
            html=html,
            headers=headers,
        )

        send_email_batch_item.additional_properties = d
        return send_email_batch_item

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
