from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.object_s3_credential import ObjectS3Credential
    from ..models.object_storage_compute_binding_secret_keys import ObjectStorageComputeBindingSecretKeys


T = TypeVar("T", bound="ObjectStorageComputeBinding")


@_attrs_define
class ObjectStorageComputeBinding:
    """Provider-neutral app-to-bucket compute binding. Rotation responses and binding lists set rotation_pending while the
    previous key remains valid during a rolling runtime refresh.

    """

    id: UUID
    bucket_id: UUID
    scope: str
    prefix: str
    credential: ObjectS3Credential
    """Bucket-scoped Gregale S3 credential metadata. The secret access key is never included in this shape."""
    secret_keys: ObjectStorageComputeBindingSecretKeys
    """Names of sealed app secrets written for a compute binding; values are never returned. A keyless binding
    names credentials_uri instead of access_key_id and secret_access_key."""
    key_prefix: str | Unset = UNSET
    """Object keys this binding is limited to; absent for a whole-bucket binding."""
    rotation_pending: bool | Unset = UNSET
    """Previous key is still valid until the rolling refresh has drained old instances."""
    keyless: bool | Unset = UNSET
    """The binding holds no stored key; the app gets short-lived credentials from its workload identity."""
    aws_sdk_defaults: bool | Unset = UNSET
    """This keyless binding also set the unprefixed AWS SDK credential, endpoint and region variables."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        bucket_id = str(self.bucket_id)

        scope = self.scope

        prefix = self.prefix

        credential = self.credential.to_dict()

        secret_keys = self.secret_keys.to_dict()

        key_prefix = self.key_prefix

        rotation_pending = self.rotation_pending

        keyless = self.keyless

        aws_sdk_defaults = self.aws_sdk_defaults

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "bucket_id": bucket_id,
                "scope": scope,
                "prefix": prefix,
                "credential": credential,
                "secret_keys": secret_keys,
            }
        )
        if key_prefix is not UNSET:
            field_dict["key_prefix"] = key_prefix
        if rotation_pending is not UNSET:
            field_dict["rotation_pending"] = rotation_pending
        if keyless is not UNSET:
            field_dict["keyless"] = keyless
        if aws_sdk_defaults is not UNSET:
            field_dict["aws_sdk_defaults"] = aws_sdk_defaults

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.object_s3_credential import ObjectS3Credential
        from ..models.object_storage_compute_binding_secret_keys import ObjectStorageComputeBindingSecretKeys

        d = dict(src_dict)
        id = UUID(d.pop("id"))

        bucket_id = UUID(d.pop("bucket_id"))

        scope = d.pop("scope")

        prefix = d.pop("prefix")

        credential = ObjectS3Credential.from_dict(d.pop("credential"))

        secret_keys = ObjectStorageComputeBindingSecretKeys.from_dict(d.pop("secret_keys"))

        key_prefix = d.pop("key_prefix", UNSET)

        rotation_pending = d.pop("rotation_pending", UNSET)

        keyless = d.pop("keyless", UNSET)

        aws_sdk_defaults = d.pop("aws_sdk_defaults", UNSET)

        object_storage_compute_binding = cls(
            id=id,
            bucket_id=bucket_id,
            scope=scope,
            prefix=prefix,
            credential=credential,
            secret_keys=secret_keys,
            key_prefix=key_prefix,
            rotation_pending=rotation_pending,
            keyless=keyless,
            aws_sdk_defaults=aws_sdk_defaults,
        )

        object_storage_compute_binding.additional_properties = d
        return object_storage_compute_binding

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
