from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.object_multipart_download_checksum import ObjectMultipartDownloadChecksum


T = TypeVar("T", bound="ObjectDownloadPlan")


@_attrs_define
class ObjectDownloadPlan:
    """Verified multipart layout and expiring proofs for the selected object revision."""

    etag: str
    """Strong quoted ETag of the selected object revision."""
    size_bytes: int
    manifest: ObjectMultipartDownloadChecksum
    """Ordered proof for one selected object revision with composite SHA-256."""
    part_proofs: list[str]
    """Short-lived proofs in the same order as the verified manifest."""
    expires_at: datetime.datetime
    version_id: UUID | Unset = UNSET
    batch_recovery: bool | Unset = UNSET
    """The batch signing endpoint accepts private recovery tokens."""
    part_range_retries: bool | Unset = UNSET
    """The signing endpoint supports single-use URLs for unread part suffixes."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        etag = self.etag

        size_bytes = self.size_bytes

        manifest = self.manifest.to_dict()

        part_proofs = self.part_proofs

        expires_at = self.expires_at.isoformat()

        version_id: str | Unset = UNSET
        if not isinstance(self.version_id, Unset):
            version_id = str(self.version_id)

        batch_recovery = self.batch_recovery

        part_range_retries = self.part_range_retries

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "etag": etag,
                "size_bytes": size_bytes,
                "manifest": manifest,
                "part_proofs": part_proofs,
                "expires_at": expires_at,
            }
        )
        if version_id is not UNSET:
            field_dict["version_id"] = version_id
        if batch_recovery is not UNSET:
            field_dict["batch_recovery"] = batch_recovery
        if part_range_retries is not UNSET:
            field_dict["part_range_retries"] = part_range_retries

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.object_multipart_download_checksum import ObjectMultipartDownloadChecksum

        d = dict(src_dict)
        etag = d.pop("etag")

        size_bytes = d.pop("size_bytes")

        manifest = ObjectMultipartDownloadChecksum.from_dict(d.pop("manifest"))

        part_proofs = cast(list[str], d.pop("part_proofs"))

        expires_at = datetime.datetime.fromisoformat(d.pop("expires_at"))

        _version_id = d.pop("version_id", UNSET)
        version_id: UUID | Unset
        if isinstance(_version_id, Unset):
            version_id = UNSET
        else:
            version_id = UUID(_version_id)

        batch_recovery = d.pop("batch_recovery", UNSET)

        part_range_retries = d.pop("part_range_retries", UNSET)

        object_download_plan = cls(
            etag=etag,
            size_bytes=size_bytes,
            manifest=manifest,
            part_proofs=part_proofs,
            expires_at=expires_at,
            version_id=version_id,
            batch_recovery=batch_recovery,
            part_range_retries=part_range_retries,
        )

        object_download_plan.additional_properties = d
        return object_download_plan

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
