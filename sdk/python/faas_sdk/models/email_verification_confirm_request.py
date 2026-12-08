from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="EmailVerificationConfirmRequest")


@_attrs_define
class EmailVerificationConfirmRequest:
    """Body of `POST /v1/auth/verify-email/confirm`."""

    token: str
    """The `token` query value of the mailed verification link."""
    link_host: str | Unset = UNSET
    """The host of the link the token came from, when the caller had the whole link. A server with a platform
    domain refuses another Gregale's link with `409 verification_link_other_server`, without spending the token."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        token = self.token

        link_host = self.link_host

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "token": token,
            }
        )
        if link_host is not UNSET:
            field_dict["link_host"] = link_host

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        token = d.pop("token")

        link_host = d.pop("link_host", UNSET)

        email_verification_confirm_request = cls(
            token=token,
            link_host=link_host,
        )

        email_verification_confirm_request.additional_properties = d
        return email_verification_confirm_request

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
