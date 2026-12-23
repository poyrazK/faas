from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.ai_task_rollout_config import AITaskRolloutConfig


T = TypeVar("T", bound="AITaskPlanRequest")


@_attrs_define
class AITaskPlanRequest:
    """Request to plan a task rollout without starting it."""

    config: AITaskRolloutConfig
    """Arms, split and stop rules of a task rollout."""
    eligible_per_day: int
    expected_completion_percent: int
    quality_failures: int
    control_quality_failures: int | Unset = UNSET
    """Optional control misses for projections with max_pass_loss_pp."""
    control_millicents: int | Unset = UNSET
    candidate_millicents: int | Unset = UNSET
    history_id: UUID | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        config = self.config.to_dict()

        eligible_per_day = self.eligible_per_day

        expected_completion_percent = self.expected_completion_percent

        quality_failures = self.quality_failures

        control_quality_failures = self.control_quality_failures

        control_millicents = self.control_millicents

        candidate_millicents = self.candidate_millicents

        history_id: str | Unset = UNSET
        if not isinstance(self.history_id, Unset):
            history_id = str(self.history_id)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "config": config,
                "eligible_per_day": eligible_per_day,
                "expected_completion_percent": expected_completion_percent,
                "quality_failures": quality_failures,
            }
        )
        if control_quality_failures is not UNSET:
            field_dict["control_quality_failures"] = control_quality_failures
        if control_millicents is not UNSET:
            field_dict["control_millicents"] = control_millicents
        if candidate_millicents is not UNSET:
            field_dict["candidate_millicents"] = candidate_millicents
        if history_id is not UNSET:
            field_dict["history_id"] = history_id

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.ai_task_rollout_config import AITaskRolloutConfig

        d = dict(src_dict)
        config = AITaskRolloutConfig.from_dict(d.pop("config"))

        eligible_per_day = d.pop("eligible_per_day")

        expected_completion_percent = d.pop("expected_completion_percent")

        quality_failures = d.pop("quality_failures")

        control_quality_failures = d.pop("control_quality_failures", UNSET)

        control_millicents = d.pop("control_millicents", UNSET)

        candidate_millicents = d.pop("candidate_millicents", UNSET)

        _history_id = d.pop("history_id", UNSET)
        history_id: UUID | Unset
        if isinstance(_history_id, Unset):
            history_id = UNSET
        else:
            history_id = UUID(_history_id)

        ai_task_plan_request = cls(
            config=config,
            eligible_per_day=eligible_per_day,
            expected_completion_percent=expected_completion_percent,
            quality_failures=quality_failures,
            control_quality_failures=control_quality_failures,
            control_millicents=control_millicents,
            candidate_millicents=candidate_millicents,
            history_id=history_id,
        )

        ai_task_plan_request.additional_properties = d
        return ai_task_plan_request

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
