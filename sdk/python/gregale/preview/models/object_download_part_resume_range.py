from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define

T = TypeVar("T", bound="ObjectDownloadPartResumeRange")


@_attrs_define
class ObjectDownloadPartResumeRange:
    """Inclusive byte range for the unread suffix of one verified multipart part. Offsets are relative to the object.
    Requires part_number, the plan's part proof header, and the original ETag or immutable version. Omit checksum_mode.

    """

    start: int
    """First unread byte strictly inside the original part."""
    end: int
    """Last byte of the original part."""

    def to_dict(self) -> dict[str, Any]:
        start = self.start

        end = self.end

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "start": start,
                "end": end,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        start = d.pop("start")

        end = d.pop("end")

        object_download_part_resume_range = cls(
            start=start,
            end=end,
        )

        return object_download_part_resume_range
