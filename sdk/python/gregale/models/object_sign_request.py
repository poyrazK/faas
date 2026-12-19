from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define

from ..models.object_sign_request_checksum_mode import (
    ObjectSignRequestChecksumMode,
    check_object_sign_request_checksum_mode,
)
from ..models.object_sign_request_if_none_match import (
    ObjectSignRequestIfNoneMatch,
    check_object_sign_request_if_none_match,
)
from ..models.object_sign_request_method import ObjectSignRequestMethod, check_object_sign_request_method
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.object_download_part_resume_range import ObjectDownloadPartResumeRange
    from ..models.object_download_resume_range import ObjectDownloadResumeRange
    from ..models.object_encryption import ObjectEncryption
    from ..models.object_sign_request_metadata import ObjectSignRequestMetadata
    from ..models.object_sign_request_tags import ObjectSignRequestTags
    from ..models.object_write_protection import ObjectWriteProtection


T = TypeVar("T", bound="ObjectSignRequest")


@_attrs_define
class ObjectSignRequest:
    """Exact object operation to authorize at the branded S3 gateway. PUT binds one durable receipt and supports an
    explicit owned encryption selection.

    """

    method: ObjectSignRequestMethod
    key: str
    version_id: UUID | Unset = UNSET
    """GET/HEAD only. Exact owned immutable public version UUID. Mutable null and native provider selectors are
    rejected. Omit for the current object."""
    part_number: int | Unset = UNSET
    """GET only. One completed part of a multipart object. Use a strong quoted if_match ETag on owned storage or an
    immutable version_id on an enrolled versioned S3 backend. The whole-object resume_range field cannot be combined
    with part_number."""
    if_match: str | Unset = UNSET
    """For GET, one strong quoted ETag pins the current object. Without checksum_mode or part_number, GET returns
    the stored bytes. For PUT, mutually exclusive with if_none_match. GCS accepts one strong quoted XML ETag or *
    and binds the observed content generation; a concurrent replacement is rejected even if it has the same ETag.
    Conditions are fixed in the signed capability."""
    if_none_match: ObjectSignRequestIfNoneMatch | Unset = UNSET
    """PUT only. Create only if no live object exists. Mutually exclusive with if_match."""
    expires_in: int | Unset = 300
    size_bytes: int | Unset = UNSET
    """Required for PUT; forbidden for GET."""
    checksum_sha256: str | Unset = UNSET
    """Base64 SHA-256 of the entire body for an enrolled signed PUT. The returned request signs x-amz-checksum-
    sha256."""
    checksum_mode: ObjectSignRequestChecksumMode | Unset = UNSET
    """GET only. Requires either an exact If-Match ETag for the current object or a public version ID."""
    verify_multipart: bool | Unset = UNSET
    """Requires checksum_mode ENABLED and a backend with multipart verification. Return the part manifest when the
    object has composite SHA-256."""
    resume_range: ObjectDownloadResumeRange | Unset = UNSET
    """Retry the remaining bytes of a verified multipart GET. Requires checksum_mode ENABLED and verify_multipart
    true. Use the same exact ETag or immutable version as the original request."""
    part_resume_range: ObjectDownloadPartResumeRange | Unset = UNSET
    """Inclusive byte range for the unread suffix of one verified multipart part. Offsets are relative to the
    object. Requires part_number, the plan's part proof header, and the original ETag or immutable version. Omit
    checksum_mode."""
    content_type: str | Unset = UNSET
    """PUT only."""
    cache_control: str | Unset = UNSET
    """Cache-Control value for PUT."""
    content_disposition: str | Unset = UNSET
    """Content-Disposition value for PUT."""
    content_encoding: str | Unset = UNSET
    """Content-Encoding value for PUT."""
    content_language: str | Unset = UNSET
    """Content-Language value for PUT."""
    metadata: ObjectSignRequestMetadata | Unset = UNSET
    """PUT-only x-amz-meta-* values."""
    tags: ObjectSignRequestTags | Unset = UNSET
    """PUT-only S3 object tags."""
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
        method: str = self.method

        key = self.key

        version_id: str | Unset = UNSET
        if not isinstance(self.version_id, Unset):
            version_id = str(self.version_id)

        part_number = self.part_number

        if_match = self.if_match

        if_none_match: str | Unset = UNSET
        if not isinstance(self.if_none_match, Unset):
            if_none_match = self.if_none_match

        expires_in = self.expires_in

        size_bytes = self.size_bytes

        checksum_sha256 = self.checksum_sha256

        checksum_mode: str | Unset = UNSET
        if not isinstance(self.checksum_mode, Unset):
            checksum_mode = self.checksum_mode

        verify_multipart = self.verify_multipart

        resume_range: dict[str, Any] | Unset = UNSET
        if not isinstance(self.resume_range, Unset):
            resume_range = self.resume_range.to_dict()

        part_resume_range: dict[str, Any] | Unset = UNSET
        if not isinstance(self.part_resume_range, Unset):
            part_resume_range = self.part_resume_range.to_dict()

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

        protection: dict[str, Any] | Unset = UNSET
        if not isinstance(self.protection, Unset):
            protection = self.protection.to_dict()

        encryption: dict[str, Any] | Unset = UNSET
        if not isinstance(self.encryption, Unset):
            encryption = self.encryption.to_dict()

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "method": method,
                "key": key,
            }
        )
        if version_id is not UNSET:
            field_dict["version_id"] = version_id
        if part_number is not UNSET:
            field_dict["part_number"] = part_number
        if if_match is not UNSET:
            field_dict["if_match"] = if_match
        if if_none_match is not UNSET:
            field_dict["if_none_match"] = if_none_match
        if expires_in is not UNSET:
            field_dict["expires_in"] = expires_in
        if size_bytes is not UNSET:
            field_dict["size_bytes"] = size_bytes
        if checksum_sha256 is not UNSET:
            field_dict["checksum_sha256"] = checksum_sha256
        if checksum_mode is not UNSET:
            field_dict["checksum_mode"] = checksum_mode
        if verify_multipart is not UNSET:
            field_dict["verify_multipart"] = verify_multipart
        if resume_range is not UNSET:
            field_dict["resume_range"] = resume_range
        if part_resume_range is not UNSET:
            field_dict["part_resume_range"] = part_resume_range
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
        if protection is not UNSET:
            field_dict["protection"] = protection
        if encryption is not UNSET:
            field_dict["encryption"] = encryption

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.object_download_part_resume_range import ObjectDownloadPartResumeRange
        from ..models.object_download_resume_range import ObjectDownloadResumeRange
        from ..models.object_encryption import ObjectEncryption
        from ..models.object_sign_request_metadata import ObjectSignRequestMetadata
        from ..models.object_sign_request_tags import ObjectSignRequestTags
        from ..models.object_write_protection import ObjectWriteProtection

        d = dict(src_dict)
        method = check_object_sign_request_method(d.pop("method"))

        key = d.pop("key")

        _version_id = d.pop("version_id", UNSET)
        version_id: UUID | Unset
        if isinstance(_version_id, Unset):
            version_id = UNSET
        else:
            version_id = UUID(_version_id)

        part_number = d.pop("part_number", UNSET)

        if_match = d.pop("if_match", UNSET)

        _if_none_match = d.pop("if_none_match", UNSET)
        if_none_match: ObjectSignRequestIfNoneMatch | Unset
        if isinstance(_if_none_match, Unset):
            if_none_match = UNSET
        else:
            if_none_match = check_object_sign_request_if_none_match(_if_none_match)

        expires_in = d.pop("expires_in", UNSET)

        size_bytes = d.pop("size_bytes", UNSET)

        checksum_sha256 = d.pop("checksum_sha256", UNSET)

        _checksum_mode = d.pop("checksum_mode", UNSET)
        checksum_mode: ObjectSignRequestChecksumMode | Unset
        if isinstance(_checksum_mode, Unset):
            checksum_mode = UNSET
        else:
            checksum_mode = check_object_sign_request_checksum_mode(_checksum_mode)

        verify_multipart = d.pop("verify_multipart", UNSET)

        _resume_range = d.pop("resume_range", UNSET)
        resume_range: ObjectDownloadResumeRange | Unset
        if isinstance(_resume_range, Unset):
            resume_range = UNSET
        else:
            resume_range = ObjectDownloadResumeRange.from_dict(_resume_range)

        _part_resume_range = d.pop("part_resume_range", UNSET)
        part_resume_range: ObjectDownloadPartResumeRange | Unset
        if isinstance(_part_resume_range, Unset):
            part_resume_range = UNSET
        else:
            part_resume_range = ObjectDownloadPartResumeRange.from_dict(_part_resume_range)

        content_type = d.pop("content_type", UNSET)

        cache_control = d.pop("cache_control", UNSET)

        content_disposition = d.pop("content_disposition", UNSET)

        content_encoding = d.pop("content_encoding", UNSET)

        content_language = d.pop("content_language", UNSET)

        _metadata = d.pop("metadata", UNSET)
        metadata: ObjectSignRequestMetadata | Unset
        if isinstance(_metadata, Unset):
            metadata = UNSET
        else:
            metadata = ObjectSignRequestMetadata.from_dict(_metadata)

        _tags = d.pop("tags", UNSET)
        tags: ObjectSignRequestTags | Unset
        if isinstance(_tags, Unset):
            tags = UNSET
        else:
            tags = ObjectSignRequestTags.from_dict(_tags)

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

        object_sign_request = cls(
            method=method,
            key=key,
            version_id=version_id,
            part_number=part_number,
            if_match=if_match,
            if_none_match=if_none_match,
            expires_in=expires_in,
            size_bytes=size_bytes,
            checksum_sha256=checksum_sha256,
            checksum_mode=checksum_mode,
            verify_multipart=verify_multipart,
            resume_range=resume_range,
            part_resume_range=part_resume_range,
            content_type=content_type,
            cache_control=cache_control,
            content_disposition=content_disposition,
            content_encoding=content_encoding,
            content_language=content_language,
            metadata=metadata,
            tags=tags,
            protection=protection,
            encryption=encryption,
        )

        return object_sign_request
