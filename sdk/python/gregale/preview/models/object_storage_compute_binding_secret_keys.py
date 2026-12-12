from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="ObjectStorageComputeBindingSecretKeys")


@_attrs_define
class ObjectStorageComputeBindingSecretKeys:
    """Names of sealed app secrets written for a compute binding; values are never returned. A keyless binding names
    credentials_uri instead of access_key_id and secret_access_key.

    """

    endpoint: str
    region: str
    bucket: str
    addressing_style: str
    access_key_id: str | Unset = UNSET
    """Variable holding the access key ID; absent for a keyless binding."""
    secret_access_key: str | Unset = UNSET
    """Variable holding the secret access key; absent for a keyless binding."""
    credentials_uri: str | Unset = UNSET
    """Variable holding a keyless binding's loopback credentials URL in the AWS container credentials format."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        endpoint = self.endpoint

        region = self.region

        bucket = self.bucket

        addressing_style = self.addressing_style

        access_key_id = self.access_key_id

        secret_access_key = self.secret_access_key

        credentials_uri = self.credentials_uri

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "endpoint": endpoint,
                "region": region,
                "bucket": bucket,
                "addressing_style": addressing_style,
            }
        )
        if access_key_id is not UNSET:
            field_dict["access_key_id"] = access_key_id
        if secret_access_key is not UNSET:
            field_dict["secret_access_key"] = secret_access_key
        if credentials_uri is not UNSET:
            field_dict["credentials_uri"] = credentials_uri

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        endpoint = d.pop("endpoint")

        region = d.pop("region")

        bucket = d.pop("bucket")

        addressing_style = d.pop("addressing_style")

        access_key_id = d.pop("access_key_id", UNSET)

        secret_access_key = d.pop("secret_access_key", UNSET)

        credentials_uri = d.pop("credentials_uri", UNSET)

        object_storage_compute_binding_secret_keys = cls(
            endpoint=endpoint,
            region=region,
            bucket=bucket,
            addressing_style=addressing_style,
            access_key_id=access_key_id,
            secret_access_key=secret_access_key,
            credentials_uri=credentials_uri,
        )

        object_storage_compute_binding_secret_keys.additional_properties = d
        return object_storage_compute_binding_secret_keys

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
