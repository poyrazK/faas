from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define

from ..models.create_object_storage_compute_binding_request_permission import (
    CreateObjectStorageComputeBindingRequestPermission,
    check_create_object_storage_compute_binding_request_permission,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="CreateObjectStorageComputeBindingRequest")


@_attrs_define
class CreateObjectStorageComputeBindingRequest:
    """Least-privilege S3 access and the environment-variable prefix for an app-to-bucket binding."""

    permission: CreateObjectStorageComputeBindingRequestPermission
    label: str | Unset = "compute"
    prefix: str | Unset = UNSET
    key_prefix: str | Unset = UNSET
    """Limit the binding's key to object keys under this literal prefix, such as segments/L0/. It must end in / and
    may not contain *, ? or [, empty segments, or . and .. segments. Requests outside it, unscoped listings and
    bucket-wide settings are denied. 403 object_storage_key_scopes_unavailable until key-scoped bindings are
    released to the account."""
    keyless: bool | Unset = False
    """Bind without a stored key. The app receives PREFIX_CREDENTIALS_URI instead of the two key variables and
    trades its workload identity there for 30-minute credentials, only in the environment the binding was created
    in. The first keyless binding in an environment also sets AWS_CONTAINER_CREDENTIALS_FULL_URI,
    AWS_ENDPOINT_URL_S3 and AWS_REGION unless the app already sets any of them. 409
    object_storage_keyless_bucket_name_taken when the app already holds a keyless binding on another bucket of the
    same name in the environment; 403 object_storage_keyless_unavailable until keyless bindings are released to the
    account."""

    def to_dict(self) -> dict[str, Any]:
        permission: str = self.permission

        label = self.label

        prefix = self.prefix

        key_prefix = self.key_prefix

        keyless = self.keyless

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "permission": permission,
            }
        )
        if label is not UNSET:
            field_dict["label"] = label
        if prefix is not UNSET:
            field_dict["prefix"] = prefix
        if key_prefix is not UNSET:
            field_dict["key_prefix"] = key_prefix
        if keyless is not UNSET:
            field_dict["keyless"] = keyless

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        permission = check_create_object_storage_compute_binding_request_permission(d.pop("permission"))

        label = d.pop("label", UNSET)

        prefix = d.pop("prefix", UNSET)

        key_prefix = d.pop("key_prefix", UNSET)

        keyless = d.pop("keyless", UNSET)

        create_object_storage_compute_binding_request = cls(
            permission=permission,
            label=label,
            prefix=prefix,
            key_prefix=key_prefix,
            keyless=keyless,
        )

        return create_object_storage_compute_binding_request
