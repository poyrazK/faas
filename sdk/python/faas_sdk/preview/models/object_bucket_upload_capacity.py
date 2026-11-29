from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.object_bucket_upload_capacity_billing_scope import (
    ObjectBucketUploadCapacityBillingScope,
    check_object_bucket_upload_capacity_billing_scope,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.object_version_inventory_breakdown import ObjectVersionInventoryBreakdown


T = TypeVar("T", bound="ObjectBucketUploadCapacity")


@_attrs_define
class ObjectBucketUploadCapacity:
    """Upload admission and inventory snapshot for a bucket and its billing scope."""

    fresh: bool
    billing_scope: ObjectBucketUploadCapacityBillingScope
    unfinished_uploads: int
    """Live multipart uploads in the selected bucket."""
    bucket_available_bytes: int | Unset = UNSET
    """Remaining bucket capacity after reservations. Omitted when accounting is stale."""
    shared_available_bytes: int | Unset = UNSET
    """Remaining account or organization capacity after reservations. Omitted when accounting is stale."""
    inventory_bytes: int | Unset = UNSET
    """Bytes in the last completed bucket inventory. Omitted until an inventory is recorded."""
    inventory_observed_at: datetime.datetime | Unset = UNSET
    """When the last completed bucket inventory was recorded."""
    bucket_capacity_bytes: int | Unset = UNSET
    """Bytes counted toward the bucket limit by upload admission including reservations. Omitted when accounting is
    stale."""
    multipart_reserved_bytes: int | Unset = UNSET
    """Bytes held in multipart part reservations in this bucket."""
    fixed_multipart_upload_bytes: int | Unset = UNSET
    """Total declared bytes of unfinished fixed-size multipart uploads. Upload admission accounts for these within
    write reservations."""
    version_inventory: ObjectVersionInventoryBreakdown | Unset = UNSET
    """Classified storage bytes from the same completed inventory as inventory_observed_at. Omitted when any data
    version could not be classified."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        fresh = self.fresh

        billing_scope: str = self.billing_scope

        unfinished_uploads = self.unfinished_uploads

        bucket_available_bytes = self.bucket_available_bytes

        shared_available_bytes = self.shared_available_bytes

        inventory_bytes = self.inventory_bytes

        inventory_observed_at: str | Unset = UNSET
        if not isinstance(self.inventory_observed_at, Unset):
            inventory_observed_at = self.inventory_observed_at.isoformat()

        bucket_capacity_bytes = self.bucket_capacity_bytes

        multipart_reserved_bytes = self.multipart_reserved_bytes

        fixed_multipart_upload_bytes = self.fixed_multipart_upload_bytes

        version_inventory: dict[str, Any] | Unset = UNSET
        if not isinstance(self.version_inventory, Unset):
            version_inventory = self.version_inventory.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "fresh": fresh,
                "billing_scope": billing_scope,
                "unfinished_uploads": unfinished_uploads,
            }
        )
        if bucket_available_bytes is not UNSET:
            field_dict["bucket_available_bytes"] = bucket_available_bytes
        if shared_available_bytes is not UNSET:
            field_dict["shared_available_bytes"] = shared_available_bytes
        if inventory_bytes is not UNSET:
            field_dict["inventory_bytes"] = inventory_bytes
        if inventory_observed_at is not UNSET:
            field_dict["inventory_observed_at"] = inventory_observed_at
        if bucket_capacity_bytes is not UNSET:
            field_dict["bucket_capacity_bytes"] = bucket_capacity_bytes
        if multipart_reserved_bytes is not UNSET:
            field_dict["multipart_reserved_bytes"] = multipart_reserved_bytes
        if fixed_multipart_upload_bytes is not UNSET:
            field_dict["fixed_multipart_upload_bytes"] = fixed_multipart_upload_bytes
        if version_inventory is not UNSET:
            field_dict["version_inventory"] = version_inventory

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.object_version_inventory_breakdown import ObjectVersionInventoryBreakdown

        d = dict(src_dict)
        fresh = d.pop("fresh")

        billing_scope = check_object_bucket_upload_capacity_billing_scope(d.pop("billing_scope"))

        unfinished_uploads = d.pop("unfinished_uploads")

        bucket_available_bytes = d.pop("bucket_available_bytes", UNSET)

        shared_available_bytes = d.pop("shared_available_bytes", UNSET)

        inventory_bytes = d.pop("inventory_bytes", UNSET)

        _inventory_observed_at = d.pop("inventory_observed_at", UNSET)
        inventory_observed_at: datetime.datetime | Unset
        if isinstance(_inventory_observed_at, Unset):
            inventory_observed_at = UNSET
        else:
            inventory_observed_at = datetime.datetime.fromisoformat(_inventory_observed_at)

        bucket_capacity_bytes = d.pop("bucket_capacity_bytes", UNSET)

        multipart_reserved_bytes = d.pop("multipart_reserved_bytes", UNSET)

        fixed_multipart_upload_bytes = d.pop("fixed_multipart_upload_bytes", UNSET)

        _version_inventory = d.pop("version_inventory", UNSET)
        version_inventory: ObjectVersionInventoryBreakdown | Unset
        if isinstance(_version_inventory, Unset):
            version_inventory = UNSET
        else:
            version_inventory = ObjectVersionInventoryBreakdown.from_dict(_version_inventory)

        object_bucket_upload_capacity = cls(
            fresh=fresh,
            billing_scope=billing_scope,
            unfinished_uploads=unfinished_uploads,
            bucket_available_bytes=bucket_available_bytes,
            shared_available_bytes=shared_available_bytes,
            inventory_bytes=inventory_bytes,
            inventory_observed_at=inventory_observed_at,
            bucket_capacity_bytes=bucket_capacity_bytes,
            multipart_reserved_bytes=multipart_reserved_bytes,
            fixed_multipart_upload_bytes=fixed_multipart_upload_bytes,
            version_inventory=version_inventory,
        )

        object_bucket_upload_capacity.additional_properties = d
        return object_bucket_upload_capacity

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
