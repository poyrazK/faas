from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define

T = TypeVar("T", bound="ObjectDownloadResumeRange")


@_attrs_define
class ObjectDownloadResumeRange:
    """Retry the remaining bytes of a verified multipart GET. Requires checksum_mode ENABLED and verify_multipart true. Use
    the same exact ETag or immutable version as the original request.

    """

    offset: int
    """Zero-based start of an original upload part."""
    size_bytes: int
    """Total size of the selected object in bytes."""

    def to_dict(self) -> dict[str, Any]:
        offset = self.offset

        size_bytes = self.size_bytes

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "offset": offset,
                "size_bytes": size_bytes,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        offset = d.pop("offset")

        size_bytes = d.pop("size_bytes")

        object_download_resume_range = cls(
            offset=offset,
            size_bytes=size_bytes,
        )

        return object_download_resume_range
