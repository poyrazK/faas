from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.object_lifecycle_object_outcomes import ObjectLifecycleObjectOutcomes
    from ..models.object_lifecycle_scan import ObjectLifecycleScan


T = TypeVar("T", bound="ObjectLifecycleScanSummary")


@_attrs_define
class ObjectLifecycleScanSummary:
    """Discovery progress and independent outcomes for lifecycle deletion and multipart cleanup."""

    scan: ObjectLifecycleScan
    """ Discovery progress; completed discovery does not imply admitted cleanup has completed. """
    pending_multipart_aborts: int
    """ Admitted aborts still awaiting verified settlement. """
    verified_multipart_aborts: int
    """ Aborts that reached verified settlement. """
    released_part_bytes: str | Unset = UNSET
    """ Exact decimal total of tracked part reservations released by verified aborts. Omitted when any verified
    abort lacks a recorded release amount. """
    object_outcomes: ObjectLifecycleObjectOutcomes | Unset = UNSET
    """ Retained object deletion journal outcomes for this scan. Empty outcome groups are omitted from the parent
    summary. """

    def to_dict(self) -> dict[str, Any]:
        scan = self.scan.to_dict()

        pending_multipart_aborts = self.pending_multipart_aborts

        verified_multipart_aborts = self.verified_multipart_aborts

        released_part_bytes = self.released_part_bytes

        object_outcomes: dict[str, Any] | Unset = UNSET
        if not isinstance(self.object_outcomes, Unset):
            object_outcomes = self.object_outcomes.to_dict()

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "scan": scan,
                "pending_multipart_aborts": pending_multipart_aborts,
                "verified_multipart_aborts": verified_multipart_aborts,
            }
        )
        if released_part_bytes is not UNSET:
            field_dict["released_part_bytes"] = released_part_bytes
        if object_outcomes is not UNSET:
            field_dict["object_outcomes"] = object_outcomes

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.object_lifecycle_object_outcomes import ObjectLifecycleObjectOutcomes
        from ..models.object_lifecycle_scan import ObjectLifecycleScan

        d = dict(src_dict)
        scan = ObjectLifecycleScan.from_dict(d.pop("scan"))

        pending_multipart_aborts = d.pop("pending_multipart_aborts")

        verified_multipart_aborts = d.pop("verified_multipart_aborts")

        released_part_bytes = d.pop("released_part_bytes", UNSET)

        _object_outcomes = d.pop("object_outcomes", UNSET)
        object_outcomes: ObjectLifecycleObjectOutcomes | Unset
        if isinstance(_object_outcomes, Unset):
            object_outcomes = UNSET
        else:
            object_outcomes = ObjectLifecycleObjectOutcomes.from_dict(_object_outcomes)

        object_lifecycle_scan_summary = cls(
            scan=scan,
            pending_multipart_aborts=pending_multipart_aborts,
            verified_multipart_aborts=verified_multipart_aborts,
            released_part_bytes=released_part_bytes,
            object_outcomes=object_outcomes,
        )

        return object_lifecycle_scan_summary
