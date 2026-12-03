from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.object_bucket_state import ObjectBucketState, check_object_bucket_state
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.object_bucket_retry import ObjectBucketRetry


T = TypeVar("T", bound="ObjectBucket")


@_attrs_define
class ObjectBucket:
    """Logical bucket metadata without upstream credentials or placement details."""

    id: UUID
    name: str
    scope: str
    region: str
    state: ObjectBucketState
    public: bool
    created_at: datetime.datetime
    serve_at: str | Unset = UNSET
    retry: ObjectBucketRetry | Unset = UNSET
    """Set while a bucket create or delete has failed and Gregale is retrying it. Reason is a bounded code, never a
    provider message."""
    conditional_multipart: bool | Unset = UNSET
    """Whether this bucket supports guarded management multipart uploads."""
    multipart_checksum_sha256: bool | Unset = UNSET
    """Whether this bucket supports SHA-256 checksums on managed multipart uploads."""
    signed_put_checksum_sha256: bool | Unset = UNSET
    """Whether this bucket supports SHA-256 checksums on managed single-request uploads."""
    verified_download_sha256: bool | Unset = UNSET
    """Whether this bucket supports verified downloads with full-object SHA-256."""
    verified_multipart_download_sha256: bool | Unset = UNSET
    """Whether verified downloads also support composite SHA-256 from multipart uploads."""
    resumable_verified_downloads: bool | Unset = UNSET
    """Whether verified multipart downloads can request signed retries from a verified part boundary."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        name = self.name

        scope = self.scope

        region = self.region

        state: str = self.state

        public = self.public

        created_at = self.created_at.isoformat()

        serve_at = self.serve_at

        retry: dict[str, Any] | Unset = UNSET
        if not isinstance(self.retry, Unset):
            retry = self.retry.to_dict()

        conditional_multipart = self.conditional_multipart

        multipart_checksum_sha256 = self.multipart_checksum_sha256

        signed_put_checksum_sha256 = self.signed_put_checksum_sha256

        verified_download_sha256 = self.verified_download_sha256

        verified_multipart_download_sha256 = self.verified_multipart_download_sha256

        resumable_verified_downloads = self.resumable_verified_downloads

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "name": name,
                "scope": scope,
                "region": region,
                "state": state,
                "public": public,
                "created_at": created_at,
            }
        )
        if serve_at is not UNSET:
            field_dict["serve_at"] = serve_at
        if retry is not UNSET:
            field_dict["retry"] = retry
        if conditional_multipart is not UNSET:
            field_dict["conditional_multipart"] = conditional_multipart
        if multipart_checksum_sha256 is not UNSET:
            field_dict["multipart_checksum_sha256"] = multipart_checksum_sha256
        if signed_put_checksum_sha256 is not UNSET:
            field_dict["signed_put_checksum_sha256"] = signed_put_checksum_sha256
        if verified_download_sha256 is not UNSET:
            field_dict["verified_download_sha256"] = verified_download_sha256
        if verified_multipart_download_sha256 is not UNSET:
            field_dict["verified_multipart_download_sha256"] = verified_multipart_download_sha256
        if resumable_verified_downloads is not UNSET:
            field_dict["resumable_verified_downloads"] = resumable_verified_downloads

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.object_bucket_retry import ObjectBucketRetry

        d = dict(src_dict)
        id = UUID(d.pop("id"))

        name = d.pop("name")

        scope = d.pop("scope")

        region = d.pop("region")

        state = check_object_bucket_state(d.pop("state"))

        public = d.pop("public")

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        serve_at = d.pop("serve_at", UNSET)

        _retry = d.pop("retry", UNSET)
        retry: ObjectBucketRetry | Unset
        if isinstance(_retry, Unset):
            retry = UNSET
        else:
            retry = ObjectBucketRetry.from_dict(_retry)

        conditional_multipart = d.pop("conditional_multipart", UNSET)

        multipart_checksum_sha256 = d.pop("multipart_checksum_sha256", UNSET)

        signed_put_checksum_sha256 = d.pop("signed_put_checksum_sha256", UNSET)

        verified_download_sha256 = d.pop("verified_download_sha256", UNSET)

        verified_multipart_download_sha256 = d.pop("verified_multipart_download_sha256", UNSET)

        resumable_verified_downloads = d.pop("resumable_verified_downloads", UNSET)

        object_bucket = cls(
            id=id,
            name=name,
            scope=scope,
            region=region,
            state=state,
            public=public,
            created_at=created_at,
            serve_at=serve_at,
            retry=retry,
            conditional_multipart=conditional_multipart,
            multipart_checksum_sha256=multipart_checksum_sha256,
            signed_put_checksum_sha256=signed_put_checksum_sha256,
            verified_download_sha256=verified_download_sha256,
            verified_multipart_download_sha256=verified_multipart_download_sha256,
            resumable_verified_downloads=resumable_verified_downloads,
        )

        object_bucket.additional_properties = d
        return object_bucket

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
