from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.object_download_part_proof import ObjectDownloadPartProof


T = TypeVar("T", bound="ObjectDownloadPartBatchRequest")


@_attrs_define
class ObjectDownloadPartBatchRequest:
    """Requests single-use URLs for a batch of parts from one verified plan."""

    key: str
    parts: list[ObjectDownloadPartProof]
    """Proofs for distinct part numbers in the order to issue them."""
    version_id: UUID | Unset = UNSET
    """Public immutable version ID used by the download plan."""
    if_match: str | Unset = UNSET
    """Strong ETag from the plan for the current object. Omit when selecting a version ID."""
    expires_in: int | Unset = UNSET
    """Optional URL lifetime in seconds."""
    recovery_token: str | Unset = UNSET
    """Private token encoding 32 random bytes in unpadded base64url. Reuse only with the same request body."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        key = self.key

        parts = []
        for parts_item_data in self.parts:
            parts_item = parts_item_data.to_dict()
            parts.append(parts_item)

        version_id: str | Unset = UNSET
        if not isinstance(self.version_id, Unset):
            version_id = str(self.version_id)

        if_match = self.if_match

        expires_in = self.expires_in

        recovery_token = self.recovery_token

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "key": key,
                "parts": parts,
            }
        )
        if version_id is not UNSET:
            field_dict["version_id"] = version_id
        if if_match is not UNSET:
            field_dict["if_match"] = if_match
        if expires_in is not UNSET:
            field_dict["expires_in"] = expires_in
        if recovery_token is not UNSET:
            field_dict["recovery_token"] = recovery_token

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.object_download_part_proof import ObjectDownloadPartProof

        d = dict(src_dict)
        key = d.pop("key")

        parts = []
        _parts = d.pop("parts")
        for parts_item_data in _parts:
            parts_item = ObjectDownloadPartProof.from_dict(parts_item_data)

            parts.append(parts_item)

        _version_id = d.pop("version_id", UNSET)
        version_id: UUID | Unset
        if isinstance(_version_id, Unset):
            version_id = UNSET
        else:
            version_id = UUID(_version_id)

        if_match = d.pop("if_match", UNSET)

        expires_in = d.pop("expires_in", UNSET)

        recovery_token = d.pop("recovery_token", UNSET)

        object_download_part_batch_request = cls(
            key=key,
            parts=parts,
            version_id=version_id,
            if_match=if_match,
            expires_in=expires_in,
            recovery_token=recovery_token,
        )

        object_download_part_batch_request.additional_properties = d
        return object_download_part_batch_request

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
