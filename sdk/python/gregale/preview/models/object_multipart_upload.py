from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.object_multipart_upload_if_none_match import (
    ObjectMultipartUploadIfNoneMatch,
    check_object_multipart_upload_if_none_match,
)
from ..models.object_multipart_upload_state import ObjectMultipartUploadState, check_object_multipart_upload_state
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.object_encryption import ObjectEncryption
    from ..models.object_multipart_upload_metadata import ObjectMultipartUploadMetadata
    from ..models.object_multipart_upload_tags import ObjectMultipartUploadTags


T = TypeVar("T", bound="ObjectMultipartUpload")


@_attrs_define
class ObjectMultipartUpload:
    """Durable provider-neutral resumable upload session. The provider upload ID is private."""

    id: UUID
    key: str
    size_bytes: int
    part_size_bytes: int
    part_count: int
    content_type: str
    state: ObjectMultipartUploadState
    expires_at: datetime.datetime
    created_at: datetime.datetime
    cache_control: str | Unset = UNSET
    content_disposition: str | Unset = UNSET
    content_encoding: str | Unset = UNSET
    content_language: str | Unset = UNSET
    metadata: ObjectMultipartUploadMetadata | Unset = UNSET
    """User metadata bound at initiation with lowercase keys."""
    tags: ObjectMultipartUploadTags | Unset = UNSET
    """Object tags bound at initiation."""
    resume_fingerprint: str | Unset = UNSET
    """File fingerprint bound at session creation."""
    checksum_algorithm: str | Unset = UNSET
    """Checksum algorithm bound when the upload was created."""
    checksum_sha256: str | Unset = UNSET
    """Provider-verified composite SHA-256 for a completed upload."""
    if_match: str | Unset = UNSET
    """Exact destination ETag bound when the upload was created."""
    if_none_match: ObjectMultipartUploadIfNoneMatch | Unset = UNSET
    """Create-only condition bound when the upload was created."""
    completion_error_code: str | Unset = UNSET
    """Persisted conditional completion rejection; retries retain the outcome."""
    etag: str | Unset = UNSET
    """Actual committed ETag when completion is confirmed."""
    version_id: str | Unset = UNSET
    """Owned public version ID when completion is confirmed; null denotes a mutable provider version."""
    encryption: ObjectEncryption | Unset = UNSET
    """Owned encryption selection for object writes and upload policies. KMS requires an enrolled Gregale key
    reference; bucket keys apply only to aws:kms. Context is canonical base64 of a bounded JSON object with unique
    string entries."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        key = self.key

        size_bytes = self.size_bytes

        part_size_bytes = self.part_size_bytes

        part_count = self.part_count

        content_type = self.content_type

        state: str = self.state

        expires_at = self.expires_at.isoformat()

        created_at = self.created_at.isoformat()

        cache_control = self.cache_control

        content_disposition = self.content_disposition

        content_encoding = self.content_encoding

        content_language = self.content_language

        metadata: dict[str, Any] | Unset = UNSET
        if not isinstance(self.metadata, Unset):
            metadata = self.metadata.to_dict()

        tags: dict[str, Any] | Unset = UNSET
        if not isinstance(self.tags, Unset):
            tags = self.tags.to_dict()

        resume_fingerprint = self.resume_fingerprint

        checksum_algorithm = self.checksum_algorithm

        checksum_sha256 = self.checksum_sha256

        if_match = self.if_match

        if_none_match: str | Unset = UNSET
        if not isinstance(self.if_none_match, Unset):
            if_none_match = self.if_none_match

        completion_error_code = self.completion_error_code

        etag = self.etag

        version_id = self.version_id

        encryption: dict[str, Any] | Unset = UNSET
        if not isinstance(self.encryption, Unset):
            encryption = self.encryption.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "key": key,
                "size_bytes": size_bytes,
                "part_size_bytes": part_size_bytes,
                "part_count": part_count,
                "content_type": content_type,
                "state": state,
                "expires_at": expires_at,
                "created_at": created_at,
            }
        )
        if cache_control is not UNSET:
            field_dict["cache_control"] = cache_control
        if content_disposition is not UNSET:
            field_dict["content_disposition"] = content_disposition
        if content_encoding is not UNSET:
            field_dict["content_encoding"] = content_encoding
        if content_language is not UNSET:
            field_dict["content_language"] = content_language
        if metadata is not UNSET:
            field_dict["metadata"] = metadata
        if tags is not UNSET:
            field_dict["tags"] = tags
        if resume_fingerprint is not UNSET:
            field_dict["resume_fingerprint"] = resume_fingerprint
        if checksum_algorithm is not UNSET:
            field_dict["checksum_algorithm"] = checksum_algorithm
        if checksum_sha256 is not UNSET:
            field_dict["checksum_sha256"] = checksum_sha256
        if if_match is not UNSET:
            field_dict["if_match"] = if_match
        if if_none_match is not UNSET:
            field_dict["if_none_match"] = if_none_match
        if completion_error_code is not UNSET:
            field_dict["completion_error_code"] = completion_error_code
        if etag is not UNSET:
            field_dict["etag"] = etag
        if version_id is not UNSET:
            field_dict["version_id"] = version_id
        if encryption is not UNSET:
            field_dict["encryption"] = encryption

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.object_encryption import ObjectEncryption
        from ..models.object_multipart_upload_metadata import ObjectMultipartUploadMetadata
        from ..models.object_multipart_upload_tags import ObjectMultipartUploadTags

        d = dict(src_dict)
        id = UUID(d.pop("id"))

        key = d.pop("key")

        size_bytes = d.pop("size_bytes")

        part_size_bytes = d.pop("part_size_bytes")

        part_count = d.pop("part_count")

        content_type = d.pop("content_type")

        state = check_object_multipart_upload_state(d.pop("state"))

        expires_at = datetime.datetime.fromisoformat(d.pop("expires_at"))

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        cache_control = d.pop("cache_control", UNSET)

        content_disposition = d.pop("content_disposition", UNSET)

        content_encoding = d.pop("content_encoding", UNSET)

        content_language = d.pop("content_language", UNSET)

        _metadata = d.pop("metadata", UNSET)
        metadata: ObjectMultipartUploadMetadata | Unset
        if isinstance(_metadata, Unset):
            metadata = UNSET
        else:
            metadata = ObjectMultipartUploadMetadata.from_dict(_metadata)

        _tags = d.pop("tags", UNSET)
        tags: ObjectMultipartUploadTags | Unset
        if isinstance(_tags, Unset):
            tags = UNSET
        else:
            tags = ObjectMultipartUploadTags.from_dict(_tags)

        resume_fingerprint = d.pop("resume_fingerprint", UNSET)

        checksum_algorithm = d.pop("checksum_algorithm", UNSET)

        checksum_sha256 = d.pop("checksum_sha256", UNSET)

        if_match = d.pop("if_match", UNSET)

        _if_none_match = d.pop("if_none_match", UNSET)
        if_none_match: ObjectMultipartUploadIfNoneMatch | Unset
        if isinstance(_if_none_match, Unset):
            if_none_match = UNSET
        else:
            if_none_match = check_object_multipart_upload_if_none_match(_if_none_match)

        completion_error_code = d.pop("completion_error_code", UNSET)

        etag = d.pop("etag", UNSET)

        version_id = d.pop("version_id", UNSET)

        _encryption = d.pop("encryption", UNSET)
        encryption: ObjectEncryption | Unset
        if isinstance(_encryption, Unset):
            encryption = UNSET
        else:
            encryption = ObjectEncryption.from_dict(_encryption)

        object_multipart_upload = cls(
            id=id,
            key=key,
            size_bytes=size_bytes,
            part_size_bytes=part_size_bytes,
            part_count=part_count,
            content_type=content_type,
            state=state,
            expires_at=expires_at,
            created_at=created_at,
            cache_control=cache_control,
            content_disposition=content_disposition,
            content_encoding=content_encoding,
            content_language=content_language,
            metadata=metadata,
            tags=tags,
            resume_fingerprint=resume_fingerprint,
            checksum_algorithm=checksum_algorithm,
            checksum_sha256=checksum_sha256,
            if_match=if_match,
            if_none_match=if_none_match,
            completion_error_code=completion_error_code,
            etag=etag,
            version_id=version_id,
            encryption=encryption,
        )

        object_multipart_upload.additional_properties = d
        return object_multipart_upload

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
