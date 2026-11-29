from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define

from ..types import UNSET, Unset

T = TypeVar("T", bound="ObjectLifecycleObjectOutcomes")


@_attrs_define
class ObjectLifecycleObjectOutcomes:
    """Retained object deletion journal outcomes for this scan. Empty outcome groups are omitted from the parent summary."""

    permanent_deletions: int
    """ Completed permanent deletions of data objects or versions. """
    delete_markers_created: int
    """ Completed current-object expirations that created delete markers. """
    expired_delete_markers_removed: int
    """ Completed removals of expired delete markers. """
    noncurrent_delete_markers_removed: int
    """ Completed removals of noncurrent delete markers. """
    current_expirations_without_marker: int
    """ Current-object expirations completed using a native generation fence without creating a marker. """
    exact_version_absences_verified: int
    """ Subset of completed version and marker removals whose receipt records explicit proof of exact-version
    absence. """
    pending: int
    """ Admitted deletions awaiting completion or confirmation. """
    deferred_by_object_lock: int
    """ Deletion receipts deferred by Object Lock during this scan. """
    unclassified_version_removals: int | Unset = UNSET
    """ Completed noncurrent version removals without a recorded target type. """

    def to_dict(self) -> dict[str, Any]:
        permanent_deletions = self.permanent_deletions

        delete_markers_created = self.delete_markers_created

        expired_delete_markers_removed = self.expired_delete_markers_removed

        noncurrent_delete_markers_removed = self.noncurrent_delete_markers_removed

        current_expirations_without_marker = self.current_expirations_without_marker

        exact_version_absences_verified = self.exact_version_absences_verified

        pending = self.pending

        deferred_by_object_lock = self.deferred_by_object_lock

        unclassified_version_removals = self.unclassified_version_removals

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "permanent_deletions": permanent_deletions,
                "delete_markers_created": delete_markers_created,
                "expired_delete_markers_removed": expired_delete_markers_removed,
                "noncurrent_delete_markers_removed": noncurrent_delete_markers_removed,
                "current_expirations_without_marker": current_expirations_without_marker,
                "exact_version_absences_verified": exact_version_absences_verified,
                "pending": pending,
                "deferred_by_object_lock": deferred_by_object_lock,
            }
        )
        if unclassified_version_removals is not UNSET:
            field_dict["unclassified_version_removals"] = unclassified_version_removals

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        permanent_deletions = d.pop("permanent_deletions")

        delete_markers_created = d.pop("delete_markers_created")

        expired_delete_markers_removed = d.pop("expired_delete_markers_removed")

        noncurrent_delete_markers_removed = d.pop("noncurrent_delete_markers_removed")

        current_expirations_without_marker = d.pop("current_expirations_without_marker")

        exact_version_absences_verified = d.pop("exact_version_absences_verified")

        pending = d.pop("pending")

        deferred_by_object_lock = d.pop("deferred_by_object_lock")

        unclassified_version_removals = d.pop("unclassified_version_removals", UNSET)

        object_lifecycle_object_outcomes = cls(
            permanent_deletions=permanent_deletions,
            delete_markers_created=delete_markers_created,
            expired_delete_markers_removed=expired_delete_markers_removed,
            noncurrent_delete_markers_removed=noncurrent_delete_markers_removed,
            current_expirations_without_marker=current_expirations_without_marker,
            exact_version_absences_verified=exact_version_absences_verified,
            pending=pending,
            deferred_by_object_lock=deferred_by_object_lock,
            unclassified_version_removals=unclassified_version_removals,
        )

        return object_lifecycle_object_outcomes
