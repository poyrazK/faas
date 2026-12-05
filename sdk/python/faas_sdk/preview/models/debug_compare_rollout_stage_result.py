from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.debug_compare_rollout_stage_result_status import (
    DebugCompareRolloutStageResultStatus,
    check_debug_compare_rollout_stage_result_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.debug_compare_rollout_stage import DebugCompareRolloutStage
    from ..models.debug_compare_window import DebugCompareWindow


T = TypeVar("T", bound="DebugCompareRolloutStageResult")


@_attrs_define
class DebugCompareRolloutStageResult:
    """Stage selection, effective comparison window, and coverage requirements for a canary comparison."""

    status: DebugCompareRolloutStageResultStatus
    stages: list[DebugCompareRolloutStage] | Unset = UNSET
    """Recorded stages in newest-first order, returned for list requests."""
    stage: DebugCompareRolloutStage | Unset = UNSET
    """A recorded canary step with its target traffic share and times."""
    window: DebugCompareWindow | Unset = UNSET
    """The effective comparison window and any retention or settlement adjustments."""
    minimum_requests: int | Unset = UNSET
    """Minimum requests per release on a route for a qualified p95 change."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        stages: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.stages, Unset):
            stages = []
            for stages_item_data in self.stages:
                stages_item = stages_item_data.to_dict()
                stages.append(stages_item)

        stage: dict[str, Any] | Unset = UNSET
        if not isinstance(self.stage, Unset):
            stage = self.stage.to_dict()

        window: dict[str, Any] | Unset = UNSET
        if not isinstance(self.window, Unset):
            window = self.window.to_dict()

        minimum_requests = self.minimum_requests

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
            }
        )
        if stages is not UNSET:
            field_dict["stages"] = stages
        if stage is not UNSET:
            field_dict["stage"] = stage
        if window is not UNSET:
            field_dict["window"] = window
        if minimum_requests is not UNSET:
            field_dict["minimum_requests"] = minimum_requests

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.debug_compare_rollout_stage import DebugCompareRolloutStage
        from ..models.debug_compare_window import DebugCompareWindow

        d = dict(src_dict)
        status = check_debug_compare_rollout_stage_result_status(d.pop("status"))

        _stages = d.pop("stages", UNSET)
        stages: list[DebugCompareRolloutStage] | Unset = UNSET
        if _stages is not UNSET:
            stages = []
            for stages_item_data in _stages:
                stages_item = DebugCompareRolloutStage.from_dict(stages_item_data)

                stages.append(stages_item)

        _stage = d.pop("stage", UNSET)
        stage: DebugCompareRolloutStage | Unset
        if isinstance(_stage, Unset):
            stage = UNSET
        else:
            stage = DebugCompareRolloutStage.from_dict(_stage)

        _window = d.pop("window", UNSET)
        window: DebugCompareWindow | Unset
        if isinstance(_window, Unset):
            window = UNSET
        else:
            window = DebugCompareWindow.from_dict(_window)

        minimum_requests = d.pop("minimum_requests", UNSET)

        debug_compare_rollout_stage_result = cls(
            status=status,
            stages=stages,
            stage=stage,
            window=window,
            minimum_requests=minimum_requests,
        )

        debug_compare_rollout_stage_result.additional_properties = d
        return debug_compare_rollout_stage_result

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
