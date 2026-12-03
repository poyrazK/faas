from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_performance_capture_status import ReleasePerformanceCaptureStatus
    from ..models.release_performance_promotion_capture import ReleasePerformancePromotionCapture
    from ..models.release_performance_rollout_stage_capture import ReleasePerformanceRolloutStageCapture
    from ..models.release_performance_snapshot_summary import ReleasePerformanceSnapshotSummary


T = TypeVar("T", bound="ReleasePerformanceSnapshotList")


@_attrs_define
class ReleasePerformanceSnapshotList:
    """Paged saved comparisons or rollout stages and promotions, according to the selected view."""

    snapshots: list[ReleasePerformanceSnapshotSummary]
    next_before: UUID | Unset = UNSET
    automatic_capture: ReleasePerformanceCaptureStatus | Unset = UNSET
    """Automatic capture state for a verified full traffic handoff."""
    rollout_stages: list[ReleasePerformanceRolloutStageCapture] | Unset = UNSET
    """Present in the rollout_stages view. Ordered by recorded start time."""
    promotions: list[ReleasePerformancePromotionCapture] | Unset = UNSET
    """Recorded 100% promotions on this rollout history page."""
    next_after: UUID | Unset = UNSET
    """Cursor for the next rollout history page."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        snapshots = []
        for snapshots_item_data in self.snapshots:
            snapshots_item = snapshots_item_data.to_dict()
            snapshots.append(snapshots_item)

        next_before: str | Unset = UNSET
        if not isinstance(self.next_before, Unset):
            next_before = str(self.next_before)

        automatic_capture: dict[str, Any] | Unset = UNSET
        if not isinstance(self.automatic_capture, Unset):
            automatic_capture = self.automatic_capture.to_dict()

        rollout_stages: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.rollout_stages, Unset):
            rollout_stages = []
            for rollout_stages_item_data in self.rollout_stages:
                rollout_stages_item = rollout_stages_item_data.to_dict()
                rollout_stages.append(rollout_stages_item)

        promotions: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.promotions, Unset):
            promotions = []
            for promotions_item_data in self.promotions:
                promotions_item = promotions_item_data.to_dict()
                promotions.append(promotions_item)

        next_after: str | Unset = UNSET
        if not isinstance(self.next_after, Unset):
            next_after = str(self.next_after)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "snapshots": snapshots,
            }
        )
        if next_before is not UNSET:
            field_dict["next_before"] = next_before
        if automatic_capture is not UNSET:
            field_dict["automatic_capture"] = automatic_capture
        if rollout_stages is not UNSET:
            field_dict["rollout_stages"] = rollout_stages
        if promotions is not UNSET:
            field_dict["promotions"] = promotions
        if next_after is not UNSET:
            field_dict["next_after"] = next_after

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_performance_capture_status import ReleasePerformanceCaptureStatus
        from ..models.release_performance_promotion_capture import ReleasePerformancePromotionCapture
        from ..models.release_performance_rollout_stage_capture import ReleasePerformanceRolloutStageCapture
        from ..models.release_performance_snapshot_summary import ReleasePerformanceSnapshotSummary

        d = dict(src_dict)
        snapshots = []
        _snapshots = d.pop("snapshots")
        for snapshots_item_data in _snapshots:
            snapshots_item = ReleasePerformanceSnapshotSummary.from_dict(snapshots_item_data)

            snapshots.append(snapshots_item)

        _next_before = d.pop("next_before", UNSET)
        next_before: UUID | Unset
        if isinstance(_next_before, Unset):
            next_before = UNSET
        else:
            next_before = UUID(_next_before)

        _automatic_capture = d.pop("automatic_capture", UNSET)
        automatic_capture: ReleasePerformanceCaptureStatus | Unset
        if isinstance(_automatic_capture, Unset):
            automatic_capture = UNSET
        else:
            automatic_capture = ReleasePerformanceCaptureStatus.from_dict(_automatic_capture)

        _rollout_stages = d.pop("rollout_stages", UNSET)
        rollout_stages: list[ReleasePerformanceRolloutStageCapture] | Unset = UNSET
        if _rollout_stages is not UNSET:
            rollout_stages = []
            for rollout_stages_item_data in _rollout_stages:
                rollout_stages_item = ReleasePerformanceRolloutStageCapture.from_dict(rollout_stages_item_data)

                rollout_stages.append(rollout_stages_item)

        _promotions = d.pop("promotions", UNSET)
        promotions: list[ReleasePerformancePromotionCapture] | Unset = UNSET
        if _promotions is not UNSET:
            promotions = []
            for promotions_item_data in _promotions:
                promotions_item = ReleasePerformancePromotionCapture.from_dict(promotions_item_data)

                promotions.append(promotions_item)

        _next_after = d.pop("next_after", UNSET)
        next_after: UUID | Unset
        if isinstance(_next_after, Unset):
            next_after = UNSET
        else:
            next_after = UUID(_next_after)

        release_performance_snapshot_list = cls(
            snapshots=snapshots,
            next_before=next_before,
            automatic_capture=automatic_capture,
            rollout_stages=rollout_stages,
            promotions=promotions,
            next_after=next_after,
        )

        release_performance_snapshot_list.additional_properties = d
        return release_performance_snapshot_list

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
