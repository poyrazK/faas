from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define

from ..types import UNSET, Unset

T = TypeVar("T", bound="CreateOrgObjectBucketBody")


@_attrs_define
class CreateOrgObjectBucketBody:
    name: str
    scope: str | Unset = "default"
    region: str | Unset = UNSET
    """Create a bucket for an organization application. Gregale region, not upstream signing region. Omit to use
    the configured default."""
    public: bool | Unset = False
    """Create a bucket for an organization application. Serve objects anonymously on the app hostname."""
    serve_at: str | Unset = UNSET
    """Create a bucket for an organization application. Immutable app path mounted when public is true."""
    object_lock: bool | Unset = False
    """Create a bucket for an organization application. Create the bucket with Object Lock. Permanent; the bucket
    keeps every object version. Some storage accepts Object Lock only when the bucket is created, so choose it here.
   """
    versioning: bool | Unset = False
    """Create a bucket for an organization application. Create the bucket versioned, on the region's versioned
    storage. Permanent; versioning cannot be suspended later, and noncurrent versions count as stored bytes. Refused
    with 409 object_storage_versioning_unavailable in a region without versioned storage."""

    def to_dict(self) -> dict[str, Any]:
        name = self.name

        scope = self.scope

        region = self.region

        public = self.public

        serve_at = self.serve_at

        object_lock = self.object_lock

        versioning = self.versioning

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "name": name,
            }
        )
        if scope is not UNSET:
            field_dict["scope"] = scope
        if region is not UNSET:
            field_dict["region"] = region
        if public is not UNSET:
            field_dict["public"] = public
        if serve_at is not UNSET:
            field_dict["serve_at"] = serve_at
        if object_lock is not UNSET:
            field_dict["object_lock"] = object_lock
        if versioning is not UNSET:
            field_dict["versioning"] = versioning

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        name = d.pop("name")

        scope = d.pop("scope", UNSET)

        region = d.pop("region", UNSET)

        public = d.pop("public", UNSET)

        serve_at = d.pop("serve_at", UNSET)

        object_lock = d.pop("object_lock", UNSET)

        versioning = d.pop("versioning", UNSET)

        create_org_object_bucket_body = cls(
            name=name,
            scope=scope,
            region=region,
            public=public,
            serve_at=serve_at,
            object_lock=object_lock,
            versioning=versioning,
        )

        return create_org_object_bucket_body
