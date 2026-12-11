from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define

from ..types import UNSET, Unset

T = TypeVar("T", bound="ObjectMultipartCompletedPart")


@_attrs_define
class ObjectMultipartCompletedPart:
    """Provider ETag returned after uploading one numbered part."""

    part_number: int
    etag: str
    checksum_sha256: str | Unset = UNSET
    """Expected base64 SHA-256 of the part. Required for SHA-256 sessions."""

    def to_dict(self) -> dict[str, Any]:
        part_number = self.part_number

        etag = self.etag

        checksum_sha256 = self.checksum_sha256

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "part_number": part_number,
                "etag": etag,
            }
        )
        if checksum_sha256 is not UNSET:
            field_dict["checksum_sha256"] = checksum_sha256

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        part_number = d.pop("part_number")

        etag = d.pop("etag")

        checksum_sha256 = d.pop("checksum_sha256", UNSET)

        object_multipart_completed_part = cls(
            part_number=part_number,
            etag=etag,
            checksum_sha256=checksum_sha256,
        )

        return object_multipart_completed_part
