from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="JobPrefixTaskCredentialResponse")


@_attrs_define
class JobPrefixTaskCredentialResponse:
    """The AWS container credentials document."""

    access_key_id: str
    secret_access_key: str
    token: str
    expiration: datetime.datetime
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        access_key_id = self.access_key_id

        secret_access_key = self.secret_access_key

        token = self.token

        expiration = self.expiration.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "AccessKeyId": access_key_id,
                "SecretAccessKey": secret_access_key,
                "Token": token,
                "Expiration": expiration,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        access_key_id = d.pop("AccessKeyId")

        secret_access_key = d.pop("SecretAccessKey")

        token = d.pop("Token")

        expiration = datetime.datetime.fromisoformat(d.pop("Expiration"))

        job_prefix_task_credential_response = cls(
            access_key_id=access_key_id,
            secret_access_key=secret_access_key,
            token=token,
            expiration=expiration,
        )

        job_prefix_task_credential_response.additional_properties = d
        return job_prefix_task_credential_response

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
