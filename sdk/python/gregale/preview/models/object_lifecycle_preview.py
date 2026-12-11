from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.object_lifecycle_delete_marker_preview import ObjectLifecycleDeleteMarkerPreview
    from ..models.object_lifecycle_multipart_upload_preview import ObjectLifecycleMultipartUploadPreview
    from ..models.object_lifecycle_preview_match import ObjectLifecyclePreviewMatch
    from ..models.object_lifecycle_version_preview import ObjectLifecycleVersionPreview


T = TypeVar("T", bound="ObjectLifecyclePreview")


@_attrs_define
class ObjectLifecyclePreview:
    """Bounded evaluation of draft lifecycle rules against stored objects, versions and active multipart uploads."""

    evaluated_at: datetime.datetime
    scanned_objects: int
    """Current data objects evaluated within the bounded version listing."""
    partial: bool
    """Additional object entries, version history, or active uploads remain outside the preview."""
    matches: list[ObjectLifecyclePreviewMatch]
    scanned_versions: int | Unset = UNSET
    """Older data versions considered when enabled noncurrent expiration rules are present."""
    older_versions: list[ObjectLifecycleVersionPreview] | Unset = UNSET
    scanned_delete_markers: int | Unset = UNSET
    """Latest delete markers considered under applicable expiration rules."""
    delete_markers: list[ObjectLifecycleDeleteMarkerPreview] | Unset = UNSET
    scanned_uploads: int | Unset = UNSET
    """Owned active multipart uploads checked when an enabled abort rule is present."""
    multipart_uploads: list[ObjectLifecycleMultipartUploadPreview] | Unset = UNSET

    def to_dict(self) -> dict[str, Any]:
        evaluated_at = self.evaluated_at.isoformat()

        scanned_objects = self.scanned_objects

        partial = self.partial

        matches = []
        for matches_item_data in self.matches:
            matches_item = matches_item_data.to_dict()
            matches.append(matches_item)

        scanned_versions = self.scanned_versions

        older_versions: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.older_versions, Unset):
            older_versions = []
            for older_versions_item_data in self.older_versions:
                older_versions_item = older_versions_item_data.to_dict()
                older_versions.append(older_versions_item)

        scanned_delete_markers = self.scanned_delete_markers

        delete_markers: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.delete_markers, Unset):
            delete_markers = []
            for delete_markers_item_data in self.delete_markers:
                delete_markers_item = delete_markers_item_data.to_dict()
                delete_markers.append(delete_markers_item)

        scanned_uploads = self.scanned_uploads

        multipart_uploads: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.multipart_uploads, Unset):
            multipart_uploads = []
            for multipart_uploads_item_data in self.multipart_uploads:
                multipart_uploads_item = multipart_uploads_item_data.to_dict()
                multipart_uploads.append(multipart_uploads_item)

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "evaluated_at": evaluated_at,
                "scanned_objects": scanned_objects,
                "partial": partial,
                "matches": matches,
            }
        )
        if scanned_versions is not UNSET:
            field_dict["scanned_versions"] = scanned_versions
        if older_versions is not UNSET:
            field_dict["older_versions"] = older_versions
        if scanned_delete_markers is not UNSET:
            field_dict["scanned_delete_markers"] = scanned_delete_markers
        if delete_markers is not UNSET:
            field_dict["delete_markers"] = delete_markers
        if scanned_uploads is not UNSET:
            field_dict["scanned_uploads"] = scanned_uploads
        if multipart_uploads is not UNSET:
            field_dict["multipart_uploads"] = multipart_uploads

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.object_lifecycle_delete_marker_preview import ObjectLifecycleDeleteMarkerPreview
        from ..models.object_lifecycle_multipart_upload_preview import ObjectLifecycleMultipartUploadPreview
        from ..models.object_lifecycle_preview_match import ObjectLifecyclePreviewMatch
        from ..models.object_lifecycle_version_preview import ObjectLifecycleVersionPreview

        d = dict(src_dict)
        evaluated_at = datetime.datetime.fromisoformat(d.pop("evaluated_at"))

        scanned_objects = d.pop("scanned_objects")

        partial = d.pop("partial")

        matches = []
        _matches = d.pop("matches")
        for matches_item_data in _matches:
            matches_item = ObjectLifecyclePreviewMatch.from_dict(matches_item_data)

            matches.append(matches_item)

        scanned_versions = d.pop("scanned_versions", UNSET)

        _older_versions = d.pop("older_versions", UNSET)
        older_versions: list[ObjectLifecycleVersionPreview] | Unset = UNSET
        if _older_versions is not UNSET:
            older_versions = []
            for older_versions_item_data in _older_versions:
                older_versions_item = ObjectLifecycleVersionPreview.from_dict(older_versions_item_data)

                older_versions.append(older_versions_item)

        scanned_delete_markers = d.pop("scanned_delete_markers", UNSET)

        _delete_markers = d.pop("delete_markers", UNSET)
        delete_markers: list[ObjectLifecycleDeleteMarkerPreview] | Unset = UNSET
        if _delete_markers is not UNSET:
            delete_markers = []
            for delete_markers_item_data in _delete_markers:
                delete_markers_item = ObjectLifecycleDeleteMarkerPreview.from_dict(delete_markers_item_data)

                delete_markers.append(delete_markers_item)

        scanned_uploads = d.pop("scanned_uploads", UNSET)

        _multipart_uploads = d.pop("multipart_uploads", UNSET)
        multipart_uploads: list[ObjectLifecycleMultipartUploadPreview] | Unset = UNSET
        if _multipart_uploads is not UNSET:
            multipart_uploads = []
            for multipart_uploads_item_data in _multipart_uploads:
                multipart_uploads_item = ObjectLifecycleMultipartUploadPreview.from_dict(multipart_uploads_item_data)

                multipart_uploads.append(multipart_uploads_item)

        object_lifecycle_preview = cls(
            evaluated_at=evaluated_at,
            scanned_objects=scanned_objects,
            partial=partial,
            matches=matches,
            scanned_versions=scanned_versions,
            older_versions=older_versions,
            scanned_delete_markers=scanned_delete_markers,
            delete_markers=delete_markers,
            scanned_uploads=scanned_uploads,
            multipart_uploads=multipart_uploads,
        )

        return object_lifecycle_preview
