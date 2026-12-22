from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.ai_task_plan_status import AITaskPlanStatus, check_ai_task_plan_status
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.ai_task_plan_simulation import AITaskPlanSimulation
    from ..models.ai_task_quality_projection import AITaskQualityProjection


T = TypeVar("T", bound="AITaskPlan")


@_attrs_define
class AITaskPlan:
    """Read-only rollout plan: arms, caps and expected cost."""

    status: AITaskPlanStatus
    eligible_tasks: int
    capped: bool
    assignments_per_arm: int
    completions_per_arm: int
    quality_minimum: int | None
    quality_minimum_one_more: int | None
    minimum_enrollment_minutes: int | None
    review_after_minutes: int
    completion_lower_percent: float | None
    quality_lower_percent: float | None
    control_spend_millicents: int | None
    candidate_spend_millicents: int | None
    quality_cost: AITaskQualityProjection | Unset = UNSET
    """Projected quality and savings of the candidate against control."""
    simulation: AITaskPlanSimulation | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        eligible_tasks = self.eligible_tasks

        capped = self.capped

        assignments_per_arm = self.assignments_per_arm

        completions_per_arm = self.completions_per_arm

        quality_minimum: int | None
        quality_minimum = self.quality_minimum

        quality_minimum_one_more: int | None
        quality_minimum_one_more = self.quality_minimum_one_more

        minimum_enrollment_minutes: int | None
        minimum_enrollment_minutes = self.minimum_enrollment_minutes

        review_after_minutes = self.review_after_minutes

        completion_lower_percent: float | None
        completion_lower_percent = self.completion_lower_percent

        quality_lower_percent: float | None
        quality_lower_percent = self.quality_lower_percent

        control_spend_millicents: int | None
        control_spend_millicents = self.control_spend_millicents

        candidate_spend_millicents: int | None
        candidate_spend_millicents = self.candidate_spend_millicents

        quality_cost: dict[str, Any] | Unset = UNSET
        if not isinstance(self.quality_cost, Unset):
            quality_cost = self.quality_cost.to_dict()

        simulation: dict[str, Any] | Unset = UNSET
        if not isinstance(self.simulation, Unset):
            simulation = self.simulation.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "eligible_tasks": eligible_tasks,
                "capped": capped,
                "assignments_per_arm": assignments_per_arm,
                "completions_per_arm": completions_per_arm,
                "quality_minimum": quality_minimum,
                "quality_minimum_one_more": quality_minimum_one_more,
                "minimum_enrollment_minutes": minimum_enrollment_minutes,
                "review_after_minutes": review_after_minutes,
                "completion_lower_percent": completion_lower_percent,
                "quality_lower_percent": quality_lower_percent,
                "control_spend_millicents": control_spend_millicents,
                "candidate_spend_millicents": candidate_spend_millicents,
            }
        )
        if quality_cost is not UNSET:
            field_dict["quality_cost"] = quality_cost
        if simulation is not UNSET:
            field_dict["simulation"] = simulation

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.ai_task_plan_simulation import AITaskPlanSimulation
        from ..models.ai_task_quality_projection import AITaskQualityProjection

        d = dict(src_dict)
        status = check_ai_task_plan_status(d.pop("status"))

        eligible_tasks = d.pop("eligible_tasks")

        capped = d.pop("capped")

        assignments_per_arm = d.pop("assignments_per_arm")

        completions_per_arm = d.pop("completions_per_arm")

        def _parse_quality_minimum(data: object) -> int | None:
            if data is None:
                return data
            return cast(int | None, data)

        quality_minimum = _parse_quality_minimum(d.pop("quality_minimum"))

        def _parse_quality_minimum_one_more(data: object) -> int | None:
            if data is None:
                return data
            return cast(int | None, data)

        quality_minimum_one_more = _parse_quality_minimum_one_more(d.pop("quality_minimum_one_more"))

        def _parse_minimum_enrollment_minutes(data: object) -> int | None:
            if data is None:
                return data
            return cast(int | None, data)

        minimum_enrollment_minutes = _parse_minimum_enrollment_minutes(d.pop("minimum_enrollment_minutes"))

        review_after_minutes = d.pop("review_after_minutes")

        def _parse_completion_lower_percent(data: object) -> float | None:
            if data is None:
                return data
            return cast(float | None, data)

        completion_lower_percent = _parse_completion_lower_percent(d.pop("completion_lower_percent"))

        def _parse_quality_lower_percent(data: object) -> float | None:
            if data is None:
                return data
            return cast(float | None, data)

        quality_lower_percent = _parse_quality_lower_percent(d.pop("quality_lower_percent"))

        def _parse_control_spend_millicents(data: object) -> int | None:
            if data is None:
                return data
            return cast(int | None, data)

        control_spend_millicents = _parse_control_spend_millicents(d.pop("control_spend_millicents"))

        def _parse_candidate_spend_millicents(data: object) -> int | None:
            if data is None:
                return data
            return cast(int | None, data)

        candidate_spend_millicents = _parse_candidate_spend_millicents(d.pop("candidate_spend_millicents"))

        _quality_cost = d.pop("quality_cost", UNSET)
        quality_cost: AITaskQualityProjection | Unset
        if isinstance(_quality_cost, Unset):
            quality_cost = UNSET
        else:
            quality_cost = AITaskQualityProjection.from_dict(_quality_cost)

        _simulation = d.pop("simulation", UNSET)
        simulation: AITaskPlanSimulation | Unset
        if isinstance(_simulation, Unset):
            simulation = UNSET
        else:
            simulation = AITaskPlanSimulation.from_dict(_simulation)

        ai_task_plan = cls(
            status=status,
            eligible_tasks=eligible_tasks,
            capped=capped,
            assignments_per_arm=assignments_per_arm,
            completions_per_arm=completions_per_arm,
            quality_minimum=quality_minimum,
            quality_minimum_one_more=quality_minimum_one_more,
            minimum_enrollment_minutes=minimum_enrollment_minutes,
            review_after_minutes=review_after_minutes,
            completion_lower_percent=completion_lower_percent,
            quality_lower_percent=quality_lower_percent,
            control_spend_millicents=control_spend_millicents,
            candidate_spend_millicents=candidate_spend_millicents,
            quality_cost=quality_cost,
            simulation=simulation,
        )

        ai_task_plan.additional_properties = d
        return ai_task_plan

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
