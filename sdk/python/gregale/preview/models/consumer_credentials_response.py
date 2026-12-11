from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.consumer_credential_status import ConsumerCredentialStatus


T = TypeVar("T", bound="ConsumerCredentialsResponse")


@_attrs_define
class ConsumerCredentialsResponse:
    """A consumer's credential fields and whether each is set."""

    credentials: list[ConsumerCredentialStatus]
    setup_url: str | Unset = UNSET
    """A short-lived signed link to the hosted page. Only on the consumer-key read."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        credentials = []
        for credentials_item_data in self.credentials:
            credentials_item = credentials_item_data.to_dict()
            credentials.append(credentials_item)

        setup_url = self.setup_url

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "credentials": credentials,
            }
        )
        if setup_url is not UNSET:
            field_dict["setup_url"] = setup_url

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.consumer_credential_status import ConsumerCredentialStatus

        d = dict(src_dict)
        credentials = []
        _credentials = d.pop("credentials")
        for credentials_item_data in _credentials:
            credentials_item = ConsumerCredentialStatus.from_dict(credentials_item_data)

            credentials.append(credentials_item)

        setup_url = d.pop("setup_url", UNSET)

        consumer_credentials_response = cls(
            credentials=credentials,
            setup_url=setup_url,
        )

        consumer_credentials_response.additional_properties = d
        return consumer_credentials_response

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
