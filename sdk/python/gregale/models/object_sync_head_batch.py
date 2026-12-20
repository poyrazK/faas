from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.object_sync_head_result import ObjectSyncHeadResult


T = TypeVar("T", bound="ObjectSyncHeadBatch")


@_attrs_define
class ObjectSyncHeadBatch:
    """Metadata results in the order of the restore preflight request."""

    entries: list[ObjectSyncHeadResult]
    http_metadata_supported: bool | Unset = UNSET
    """The API can return stored HTTP metadata for observed revisions."""
    user_metadata_supported: bool | Unset = UNSET
    """The API can return stored user metadata for observed revisions."""
    encoding_and_language_supported: bool | Unset = UNSET
    """The API can verify stored Content-Encoding and Content-Language for observed revisions."""
    tags_supported: bool | Unset = UNSET
    """The backend can read tags for the selected revision."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        entries = []
        for entries_item_data in self.entries:
            entries_item = entries_item_data.to_dict()
            entries.append(entries_item)

        http_metadata_supported = self.http_metadata_supported

        user_metadata_supported = self.user_metadata_supported

        encoding_and_language_supported = self.encoding_and_language_supported

        tags_supported = self.tags_supported

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "entries": entries,
            }
        )
        if http_metadata_supported is not UNSET:
            field_dict["http_metadata_supported"] = http_metadata_supported
        if user_metadata_supported is not UNSET:
            field_dict["user_metadata_supported"] = user_metadata_supported
        if encoding_and_language_supported is not UNSET:
            field_dict["encoding_and_language_supported"] = encoding_and_language_supported
        if tags_supported is not UNSET:
            field_dict["tags_supported"] = tags_supported

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.object_sync_head_result import ObjectSyncHeadResult

        d = dict(src_dict)
        entries = []
        _entries = d.pop("entries")
        for entries_item_data in _entries:
            entries_item = ObjectSyncHeadResult.from_dict(entries_item_data)

            entries.append(entries_item)

        http_metadata_supported = d.pop("http_metadata_supported", UNSET)

        user_metadata_supported = d.pop("user_metadata_supported", UNSET)

        encoding_and_language_supported = d.pop("encoding_and_language_supported", UNSET)

        tags_supported = d.pop("tags_supported", UNSET)

        object_sync_head_batch = cls(
            entries=entries,
            http_metadata_supported=http_metadata_supported,
            user_metadata_supported=user_metadata_supported,
            encoding_and_language_supported=encoding_and_language_supported,
            tags_supported=tags_supported,
        )

        object_sync_head_batch.additional_properties = d
        return object_sync_head_batch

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
