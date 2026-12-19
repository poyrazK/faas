from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.object_sync_head_result_status import ObjectSyncHeadResultStatus, check_object_sync_head_result_status
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.object_http_metadata import ObjectHTTPMetadata
    from ..models.object_sync_head_result_tags import ObjectSyncHeadResultTags
    from ..models.object_sync_head_result_user_metadata import ObjectSyncHeadResultUserMetadata


T = TypeVar("T", bound="ObjectSyncHeadResult")


@_attrs_define
class ObjectSyncHeadResult:
    """Outcome of inspecting a single planned restore source."""

    key: str
    status: ObjectSyncHeadResultStatus
    version_id: UUID | Unset = UNSET
    """Requested public version ID when supplied."""
    etag: str | Unset = UNSET
    """Strong quoted ETag for an observed revision."""
    size_bytes: int | Unset = UNSET
    """Object size for an observed revision."""
    http_metadata: ObjectHTTPMetadata | Unset = UNSET
    """Stored HTTP metadata of the selected revision. Missing fields have no stored value."""
    user_metadata: ObjectSyncHeadResultUserMetadata | Unset = UNSET
    """Stored user metadata with lowercase keys. An empty map means the object has no user metadata. Omitted when
    unavailable."""
    tags: ObjectSyncHeadResultTags | Unset = UNSET
    """Observed tag set. An empty map confirms no tags. Omitted when tags were not read."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        key = self.key

        status: str = self.status

        version_id: str | Unset = UNSET
        if not isinstance(self.version_id, Unset):
            version_id = str(self.version_id)

        etag = self.etag

        size_bytes = self.size_bytes

        http_metadata: dict[str, Any] | Unset = UNSET
        if not isinstance(self.http_metadata, Unset):
            http_metadata = self.http_metadata.to_dict()

        user_metadata: dict[str, Any] | Unset = UNSET
        if not isinstance(self.user_metadata, Unset):
            user_metadata = self.user_metadata.to_dict()

        tags: dict[str, Any] | Unset = UNSET
        if not isinstance(self.tags, Unset):
            tags = self.tags.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "key": key,
                "status": status,
            }
        )
        if version_id is not UNSET:
            field_dict["version_id"] = version_id
        if etag is not UNSET:
            field_dict["etag"] = etag
        if size_bytes is not UNSET:
            field_dict["size_bytes"] = size_bytes
        if http_metadata is not UNSET:
            field_dict["http_metadata"] = http_metadata
        if user_metadata is not UNSET:
            field_dict["user_metadata"] = user_metadata
        if tags is not UNSET:
            field_dict["tags"] = tags

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.object_http_metadata import ObjectHTTPMetadata
        from ..models.object_sync_head_result_tags import ObjectSyncHeadResultTags
        from ..models.object_sync_head_result_user_metadata import ObjectSyncHeadResultUserMetadata

        d = dict(src_dict)
        key = d.pop("key")

        status = check_object_sync_head_result_status(d.pop("status"))

        _version_id = d.pop("version_id", UNSET)
        version_id: UUID | Unset
        if isinstance(_version_id, Unset):
            version_id = UNSET
        else:
            version_id = UUID(_version_id)

        etag = d.pop("etag", UNSET)

        size_bytes = d.pop("size_bytes", UNSET)

        _http_metadata = d.pop("http_metadata", UNSET)
        http_metadata: ObjectHTTPMetadata | Unset
        if isinstance(_http_metadata, Unset):
            http_metadata = UNSET
        else:
            http_metadata = ObjectHTTPMetadata.from_dict(_http_metadata)

        _user_metadata = d.pop("user_metadata", UNSET)
        user_metadata: ObjectSyncHeadResultUserMetadata | Unset
        if isinstance(_user_metadata, Unset):
            user_metadata = UNSET
        else:
            user_metadata = ObjectSyncHeadResultUserMetadata.from_dict(_user_metadata)

        _tags = d.pop("tags", UNSET)
        tags: ObjectSyncHeadResultTags | Unset
        if isinstance(_tags, Unset):
            tags = UNSET
        else:
            tags = ObjectSyncHeadResultTags.from_dict(_tags)

        object_sync_head_result = cls(
            key=key,
            status=status,
            version_id=version_id,
            etag=etag,
            size_bytes=size_bytes,
            http_metadata=http_metadata,
            user_metadata=user_metadata,
            tags=tags,
        )

        object_sync_head_result.additional_properties = d
        return object_sync_head_result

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
