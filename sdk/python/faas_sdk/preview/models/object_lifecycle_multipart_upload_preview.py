from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define

from ..models.object_lifecycle_multipart_upload_preview_status import (
    ObjectLifecycleMultipartUploadPreviewStatus,
    check_object_lifecycle_multipart_upload_preview_status,
)

T = TypeVar("T", bound="ObjectLifecycleMultipartUploadPreview")


@_attrs_define
class ObjectLifecycleMultipartUploadPreview:
    """An active multipart upload evaluated against a draft abort rule."""

    upload_id: UUID
    """Gregale multipart session ID."""
    key: str
    created_at: datetime.datetime
    rule_id: str
    status: ObjectLifecycleMultipartUploadPreviewStatus
    """Busy indicates an active upload lease, an undrained signed part URL, or a pending part write."""
    reserved_part_bytes: int
    """Tracked part reservations reclaimed after verified abort cleanup."""

    def to_dict(self) -> dict[str, Any]:
        upload_id = str(self.upload_id)

        key = self.key

        created_at = self.created_at.isoformat()

        rule_id = self.rule_id

        status: str = self.status

        reserved_part_bytes = self.reserved_part_bytes

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "upload_id": upload_id,
                "key": key,
                "created_at": created_at,
                "rule_id": rule_id,
                "status": status,
                "reserved_part_bytes": reserved_part_bytes,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        upload_id = UUID(d.pop("upload_id"))

        key = d.pop("key")

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        rule_id = d.pop("rule_id")

        status = check_object_lifecycle_multipart_upload_preview_status(d.pop("status"))

        reserved_part_bytes = d.pop("reserved_part_bytes")

        object_lifecycle_multipart_upload_preview = cls(
            upload_id=upload_id,
            key=key,
            created_at=created_at,
            rule_id=rule_id,
            status=status,
            reserved_part_bytes=reserved_part_bytes,
        )

        return object_lifecycle_multipart_upload_preview
