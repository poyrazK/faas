from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.ai_task_fallback_review import AITaskFallbackReview
    from ..models.ai_task_quality_review import AITaskQualityReview
    from ..models.ai_task_report import AITaskReport
    from ..models.ai_task_rollout import AITaskRollout
    from ..models.ai_task_rollout_review_targets_item import AITaskRolloutReviewTargetsItem


T = TypeVar("T", bound="AITaskRolloutReview")


@_attrs_define
class AITaskRolloutReview:
    """A rollout's measured results and recommendation."""

    rollout: AITaskRollout
    """A task rollout and its current state."""
    report: AITaskReport
    """A task study's measured results and recommendation."""
    matures_at: datetime.datetime
    eligible_tasks: int
    open_calls: int
    control_fallback_percent: float
    candidate_fallback_percent: float
    targets: list[AITaskRolloutReviewTargetsItem]
    quality_cost: AITaskQualityReview | Unset = UNSET
    """Observation only. Manual promotion always uses the original recommendation."""
    fallback_analysis: AITaskFallbackReview | Unset = UNSET
    """Optional observational breakdown by assigned route. Never consulted for promotion."""
    control_lost_tasks: int | Unset = UNSET
    """Measured control tasks that lost a call when a gateway stopped unexpectedly. Up to 2% of each arm is left
    out of the report; above that they stay in it and block a promotion with incomplete_spend."""
    candidate_lost_tasks: int | Unset = UNSET
    """The same count for the candidate."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        rollout = self.rollout.to_dict()

        report = self.report.to_dict()

        matures_at = self.matures_at.isoformat()

        eligible_tasks = self.eligible_tasks

        open_calls = self.open_calls

        control_fallback_percent = self.control_fallback_percent

        candidate_fallback_percent = self.candidate_fallback_percent

        targets = []
        for targets_item_data in self.targets:
            targets_item = targets_item_data.to_dict()
            targets.append(targets_item)

        quality_cost: dict[str, Any] | Unset = UNSET
        if not isinstance(self.quality_cost, Unset):
            quality_cost = self.quality_cost.to_dict()

        fallback_analysis: dict[str, Any] | Unset = UNSET
        if not isinstance(self.fallback_analysis, Unset):
            fallback_analysis = self.fallback_analysis.to_dict()

        control_lost_tasks = self.control_lost_tasks

        candidate_lost_tasks = self.candidate_lost_tasks

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "rollout": rollout,
                "report": report,
                "matures_at": matures_at,
                "eligible_tasks": eligible_tasks,
                "open_calls": open_calls,
                "control_fallback_percent": control_fallback_percent,
                "candidate_fallback_percent": candidate_fallback_percent,
                "targets": targets,
            }
        )
        if quality_cost is not UNSET:
            field_dict["quality_cost"] = quality_cost
        if fallback_analysis is not UNSET:
            field_dict["fallback_analysis"] = fallback_analysis
        if control_lost_tasks is not UNSET:
            field_dict["control_lost_tasks"] = control_lost_tasks
        if candidate_lost_tasks is not UNSET:
            field_dict["candidate_lost_tasks"] = candidate_lost_tasks

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.ai_task_fallback_review import AITaskFallbackReview
        from ..models.ai_task_quality_review import AITaskQualityReview
        from ..models.ai_task_report import AITaskReport
        from ..models.ai_task_rollout import AITaskRollout
        from ..models.ai_task_rollout_review_targets_item import AITaskRolloutReviewTargetsItem

        d = dict(src_dict)
        rollout = AITaskRollout.from_dict(d.pop("rollout"))

        report = AITaskReport.from_dict(d.pop("report"))

        matures_at = datetime.datetime.fromisoformat(d.pop("matures_at"))

        eligible_tasks = d.pop("eligible_tasks")

        open_calls = d.pop("open_calls")

        control_fallback_percent = d.pop("control_fallback_percent")

        candidate_fallback_percent = d.pop("candidate_fallback_percent")

        targets = []
        _targets = d.pop("targets")
        for targets_item_data in _targets:
            targets_item = AITaskRolloutReviewTargetsItem.from_dict(targets_item_data)

            targets.append(targets_item)

        _quality_cost = d.pop("quality_cost", UNSET)
        quality_cost: AITaskQualityReview | Unset
        if isinstance(_quality_cost, Unset):
            quality_cost = UNSET
        else:
            quality_cost = AITaskQualityReview.from_dict(_quality_cost)

        _fallback_analysis = d.pop("fallback_analysis", UNSET)
        fallback_analysis: AITaskFallbackReview | Unset
        if isinstance(_fallback_analysis, Unset):
            fallback_analysis = UNSET
        else:
            fallback_analysis = AITaskFallbackReview.from_dict(_fallback_analysis)

        control_lost_tasks = d.pop("control_lost_tasks", UNSET)

        candidate_lost_tasks = d.pop("candidate_lost_tasks", UNSET)

        ai_task_rollout_review = cls(
            rollout=rollout,
            report=report,
            matures_at=matures_at,
            eligible_tasks=eligible_tasks,
            open_calls=open_calls,
            control_fallback_percent=control_fallback_percent,
            candidate_fallback_percent=candidate_fallback_percent,
            targets=targets,
            quality_cost=quality_cost,
            fallback_analysis=fallback_analysis,
            control_lost_tasks=control_lost_tasks,
            candidate_lost_tasks=candidate_lost_tasks,
        )

        ai_task_rollout_review.additional_properties = d
        return ai_task_rollout_review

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
