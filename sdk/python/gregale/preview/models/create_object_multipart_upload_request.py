from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define

from ..models.create_object_multipart_upload_request_checksum_algorithm import (
    CreateObjectMultipartUploadRequestChecksumAlgorithm,
    check_create_object_multipart_upload_request_checksum_algorithm,
)
from ..models.create_object_multipart_upload_request_if_none_match import (
    CreateObjectMultipartUploadRequestIfNoneMatch,
    check_create_object_multipart_upload_request_if_none_match,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.create_object_multipart_upload_request_metadata import CreateObjectMultipartUploadRequestMetadata
    from ..models.create_object_multipart_upload_request_tags import CreateObjectMultipartUploadRequestTags
    from ..models.object_encryption import ObjectEncryption
    from ..models.object_write_protection import ObjectWriteProtection


T = TypeVar("T", bound="CreateObjectMultipartUploadRequest")


@_attrs_define
class CreateObjectMultipartUploadRequest:
    """Final object identity, total size and optional owned encryption frozen at initiation for a resumable upload."""

    key: str
    size_bytes: int
    content_type: str | Unset = UNSET
    cache_control: str | Unset = UNSET
    content_disposition: str | Unset = UNSET
    content_encoding: str | Unset = UNSET
    content_language: str | Unset = UNSET
    metadata: CreateObjectMultipartUploadRequestMetadata | Unset = UNSET
    """User metadata to store with the completed object. Supply keys without the x-amz-meta- prefix."""
    tags: CreateObjectMultipartUploadRequestTags | Unset = UNSET
    """Object tags to store when the upload completes."""
    resume_fingerprint: str | Unset = UNSET
    """Optional client file fingerprint. Retries must supply the same fingerprint to reuse an active upload."""
    checksum_algorithm: CreateObjectMultipartUploadRequestChecksumAlgorithm | Unset = UNSET
    """Require SHA-256 for every part on a supported bucket."""
    if_match: str | Unset = UNSET
    """A single strong quoted ETag. The provider must match it at completion. Mutually exclusive with
    if_none_match."""
    if_none_match: CreateObjectMultipartUploadRequestIfNoneMatch | Unset = UNSET
    """The provider must find no current object at completion. Mutually exclusive with if_match."""
    protection: ObjectWriteProtection | Unset = UNSET
    """Fixed or enrolled event retention and an independent legal hold for a new object version. Omitted retention
    inherits the immutable admitted bucket default. Event hold ON requires one days or years duration and permits an
    optional minimum date. Event hold OFF on creation requires an explicit fixed date and no duration. Governance
    bypass is unsupported."""
    encryption: ObjectEncryption | Unset = UNSET
    """Owned encryption selection for object writes and upload policies. KMS requires an enrolled Gregale key
    reference; bucket keys apply only to aws:kms. Context is canonical base64 of a bounded JSON object with unique
    string entries."""

    def to_dict(self) -> dict[str, Any]:
        key = self.key

        size_bytes = self.size_bytes

        content_type = self.content_type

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

        checksum_algorithm: str | Unset = UNSET
        if not isinstance(self.checksum_algorithm, Unset):
            checksum_algorithm = self.checksum_algorithm

        if_match = self.if_match

        if_none_match: str | Unset = UNSET
        if not isinstance(self.if_none_match, Unset):
            if_none_match = self.if_none_match

        protection: dict[str, Any] | Unset = UNSET
        if not isinstance(self.protection, Unset):
            protection = self.protection.to_dict()

        encryption: dict[str, Any] | Unset = UNSET
        if not isinstance(self.encryption, Unset):
            encryption = self.encryption.to_dict()

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "key": key,
                "size_bytes": size_bytes,
            }
        )
        if content_type is not UNSET:
            field_dict["content_type"] = content_type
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
        if if_match is not UNSET:
            field_dict["if_match"] = if_match
        if if_none_match is not UNSET:
            field_dict["if_none_match"] = if_none_match
        if protection is not UNSET:
            field_dict["protection"] = protection
        if encryption is not UNSET:
            field_dict["encryption"] = encryption

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.create_object_multipart_upload_request_metadata import CreateObjectMultipartUploadRequestMetadata
        from ..models.create_object_multipart_upload_request_tags import CreateObjectMultipartUploadRequestTags
        from ..models.object_encryption import ObjectEncryption
        from ..models.object_write_protection import ObjectWriteProtection

        d = dict(src_dict)
        key = d.pop("key")

        size_bytes = d.pop("size_bytes")

        content_type = d.pop("content_type", UNSET)

        cache_control = d.pop("cache_control", UNSET)

        content_disposition = d.pop("content_disposition", UNSET)

        content_encoding = d.pop("content_encoding", UNSET)

        content_language = d.pop("content_language", UNSET)

        _metadata = d.pop("metadata", UNSET)
        metadata: CreateObjectMultipartUploadRequestMetadata | Unset
        if isinstance(_metadata, Unset):
            metadata = UNSET
        else:
            metadata = CreateObjectMultipartUploadRequestMetadata.from_dict(_metadata)

        _tags = d.pop("tags", UNSET)
        tags: CreateObjectMultipartUploadRequestTags | Unset
        if isinstance(_tags, Unset):
            tags = UNSET
        else:
            tags = CreateObjectMultipartUploadRequestTags.from_dict(_tags)

        resume_fingerprint = d.pop("resume_fingerprint", UNSET)

        _checksum_algorithm = d.pop("checksum_algorithm", UNSET)
        checksum_algorithm: CreateObjectMultipartUploadRequestChecksumAlgorithm | Unset
        if isinstance(_checksum_algorithm, Unset):
            checksum_algorithm = UNSET
        else:
            checksum_algorithm = check_create_object_multipart_upload_request_checksum_algorithm(_checksum_algorithm)

        if_match = d.pop("if_match", UNSET)

        _if_none_match = d.pop("if_none_match", UNSET)
        if_none_match: CreateObjectMultipartUploadRequestIfNoneMatch | Unset
        if isinstance(_if_none_match, Unset):
            if_none_match = UNSET
        else:
            if_none_match = check_create_object_multipart_upload_request_if_none_match(_if_none_match)

        _protection = d.pop("protection", UNSET)
        protection: ObjectWriteProtection | Unset
        if isinstance(_protection, Unset):
            protection = UNSET
        else:
            protection = ObjectWriteProtection.from_dict(_protection)

        _encryption = d.pop("encryption", UNSET)
        encryption: ObjectEncryption | Unset
        if isinstance(_encryption, Unset):
            encryption = UNSET
        else:
            encryption = ObjectEncryption.from_dict(_encryption)

        create_object_multipart_upload_request = cls(
            key=key,
            size_bytes=size_bytes,
            content_type=content_type,
            cache_control=cache_control,
            content_disposition=content_disposition,
            content_encoding=content_encoding,
            content_language=content_language,
            metadata=metadata,
            tags=tags,
            resume_fingerprint=resume_fingerprint,
            checksum_algorithm=checksum_algorithm,
            if_match=if_match,
            if_none_match=if_none_match,
            protection=protection,
            encryption=encryption,
        )

        return create_object_multipart_upload_request
