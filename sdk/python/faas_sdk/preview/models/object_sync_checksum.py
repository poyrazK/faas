from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.object_multipart_download_checksum import ObjectMultipartDownloadChecksum


T = TypeVar("T", bound="ObjectSyncChecksum")


@_attrs_define
class ObjectSyncChecksum:
    """Checksum metadata for the selected object revision in a sync plan."""

    etag: str
    """Strong quoted ETag of the selected revision."""
    size_bytes: int
    version_id: UUID | Unset = UNSET
    """Owned immutable version ID when selected by the request."""
    sha256: str | Unset = UNSET
    """Base64-encoded full-object SHA-256."""
    multipart_checksum: ObjectMultipartDownloadChecksum | Unset = UNSET
    """Ordered proof for one selected object revision with composite SHA-256."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        etag = self.etag

        size_bytes = self.size_bytes

        version_id: str | Unset = UNSET
        if not isinstance(self.version_id, Unset):
            version_id = str(self.version_id)

        sha256 = self.sha256

        multipart_checksum: dict[str, Any] | Unset = UNSET
        if not isinstance(self.multipart_checksum, Unset):
            multipart_checksum = self.multipart_checksum.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "etag": etag,
                "size_bytes": size_bytes,
            }
        )
        if version_id is not UNSET:
            field_dict["version_id"] = version_id
        if sha256 is not UNSET:
            field_dict["sha256"] = sha256
        if multipart_checksum is not UNSET:
            field_dict["multipart_checksum"] = multipart_checksum

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.object_multipart_download_checksum import ObjectMultipartDownloadChecksum

        d = dict(src_dict)
        etag = d.pop("etag")

        size_bytes = d.pop("size_bytes")

        _version_id = d.pop("version_id", UNSET)
        version_id: UUID | Unset
        if isinstance(_version_id, Unset):
            version_id = UNSET
        else:
            version_id = UUID(_version_id)

        sha256 = d.pop("sha256", UNSET)

        _multipart_checksum = d.pop("multipart_checksum", UNSET)
        multipart_checksum: ObjectMultipartDownloadChecksum | Unset
        if isinstance(_multipart_checksum, Unset):
            multipart_checksum = UNSET
        else:
            multipart_checksum = ObjectMultipartDownloadChecksum.from_dict(_multipart_checksum)

        object_sync_checksum = cls(
            etag=etag,
            size_bytes=size_bytes,
            version_id=version_id,
            sha256=sha256,
            multipart_checksum=multipart_checksum,
        )

        object_sync_checksum.additional_properties = d
        return object_sync_checksum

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
