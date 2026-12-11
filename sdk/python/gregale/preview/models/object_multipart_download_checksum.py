from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.object_multipart_download_part import ObjectMultipartDownloadPart


T = TypeVar("T", bound="ObjectMultipartDownloadChecksum")


@_attrs_define
class ObjectMultipartDownloadChecksum:
    """Ordered proof for one selected object revision with composite SHA-256."""

    checksum_sha256: str
    """Base64 composite SHA-256 with the part count suffix."""
    parts: list[ObjectMultipartDownloadPart]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        checksum_sha256 = self.checksum_sha256

        parts = []
        for parts_item_data in self.parts:
            parts_item = parts_item_data.to_dict()
            parts.append(parts_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "checksum_sha256": checksum_sha256,
                "parts": parts,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.object_multipart_download_part import ObjectMultipartDownloadPart

        d = dict(src_dict)
        checksum_sha256 = d.pop("checksum_sha256")

        parts = []
        _parts = d.pop("parts")
        for parts_item_data in _parts:
            parts_item = ObjectMultipartDownloadPart.from_dict(parts_item_data)

            parts.append(parts_item)

        object_multipart_download_checksum = cls(
            checksum_sha256=checksum_sha256,
            parts=parts,
        )

        object_multipart_download_checksum.additional_properties = d
        return object_multipart_download_checksum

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
