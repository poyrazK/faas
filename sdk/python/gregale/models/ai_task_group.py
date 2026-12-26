from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.ai_task_group_arm import AITaskGroupArm, check_ai_task_group_arm
from ..models.ai_task_group_dimension import AITaskGroupDimension, check_ai_task_group_dimension

T = TypeVar("T", bound="AITaskGroup")


@_attrs_define
class AITaskGroup:
    """Metrics for one group of tasks in a study."""

    tasks: int
    completed: int
    failed: int
    missing: int
    pending: int
    quality_passed: int
    gateway_calls: int
    provider_attempts: int
    failed_calls: int
    without_calls: int
    uncertain_spend_tasks: int
    off_route_tasks: int
    ai_spend_millicents: int
    ai_millicents_per_completion: int | None
    completion_percent: float
    outcome_coverage_percent: float
    quality_percent: float | None
    p50_completion_ms: int | None
    p95_completion_ms: int | None
    arm: AITaskGroupArm
    dimension: AITaskGroupDimension
    value: str
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        tasks = self.tasks

        completed = self.completed

        failed = self.failed

        missing = self.missing

        pending = self.pending

        quality_passed = self.quality_passed

        gateway_calls = self.gateway_calls

        provider_attempts = self.provider_attempts

        failed_calls = self.failed_calls

        without_calls = self.without_calls

        uncertain_spend_tasks = self.uncertain_spend_tasks

        off_route_tasks = self.off_route_tasks

        ai_spend_millicents = self.ai_spend_millicents

        ai_millicents_per_completion: int | None
        ai_millicents_per_completion = self.ai_millicents_per_completion

        completion_percent = self.completion_percent

        outcome_coverage_percent = self.outcome_coverage_percent

        quality_percent: float | None
        quality_percent = self.quality_percent

        p50_completion_ms: int | None
        p50_completion_ms = self.p50_completion_ms

        p95_completion_ms: int | None
        p95_completion_ms = self.p95_completion_ms

        arm: str = self.arm

        dimension: str = self.dimension

        value = self.value

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "tasks": tasks,
                "completed": completed,
                "failed": failed,
                "missing": missing,
                "pending": pending,
                "quality_passed": quality_passed,
                "gateway_calls": gateway_calls,
                "provider_attempts": provider_attempts,
                "failed_calls": failed_calls,
                "without_calls": without_calls,
                "uncertain_spend_tasks": uncertain_spend_tasks,
                "off_route_tasks": off_route_tasks,
                "ai_spend_millicents": ai_spend_millicents,
                "ai_millicents_per_completion": ai_millicents_per_completion,
                "completion_percent": completion_percent,
                "outcome_coverage_percent": outcome_coverage_percent,
                "quality_percent": quality_percent,
                "p50_completion_ms": p50_completion_ms,
                "p95_completion_ms": p95_completion_ms,
                "arm": arm,
                "dimension": dimension,
                "value": value,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        tasks = d.pop("tasks")

        completed = d.pop("completed")

        failed = d.pop("failed")

        missing = d.pop("missing")

        pending = d.pop("pending")

        quality_passed = d.pop("quality_passed")

        gateway_calls = d.pop("gateway_calls")

        provider_attempts = d.pop("provider_attempts")

        failed_calls = d.pop("failed_calls")

        without_calls = d.pop("without_calls")

        uncertain_spend_tasks = d.pop("uncertain_spend_tasks")

        off_route_tasks = d.pop("off_route_tasks")

        ai_spend_millicents = d.pop("ai_spend_millicents")

        def _parse_ai_millicents_per_completion(data: object) -> int | None:
            if data is None:
                return data
            return cast(int | None, data)

        ai_millicents_per_completion = _parse_ai_millicents_per_completion(d.pop("ai_millicents_per_completion"))

        completion_percent = d.pop("completion_percent")

        outcome_coverage_percent = d.pop("outcome_coverage_percent")

        def _parse_quality_percent(data: object) -> float | None:
            if data is None:
                return data
            return cast(float | None, data)

        quality_percent = _parse_quality_percent(d.pop("quality_percent"))

        def _parse_p50_completion_ms(data: object) -> int | None:
            if data is None:
                return data
            return cast(int | None, data)

        p50_completion_ms = _parse_p50_completion_ms(d.pop("p50_completion_ms"))

        def _parse_p95_completion_ms(data: object) -> int | None:
            if data is None:
                return data
            return cast(int | None, data)

        p95_completion_ms = _parse_p95_completion_ms(d.pop("p95_completion_ms"))

        arm = check_ai_task_group_arm(d.pop("arm"))

        dimension = check_ai_task_group_dimension(d.pop("dimension"))

        value = d.pop("value")

        ai_task_group = cls(
            tasks=tasks,
            completed=completed,
            failed=failed,
            missing=missing,
            pending=pending,
            quality_passed=quality_passed,
            gateway_calls=gateway_calls,
            provider_attempts=provider_attempts,
            failed_calls=failed_calls,
            without_calls=without_calls,
            uncertain_spend_tasks=uncertain_spend_tasks,
            off_route_tasks=off_route_tasks,
            ai_spend_millicents=ai_spend_millicents,
            ai_millicents_per_completion=ai_millicents_per_completion,
            completion_percent=completion_percent,
            outcome_coverage_percent=outcome_coverage_percent,
            quality_percent=quality_percent,
            p50_completion_ms=p50_completion_ms,
            p95_completion_ms=p95_completion_ms,
            arm=arm,
            dimension=dimension,
            value=value,
        )

        ai_task_group.additional_properties = d
        return ai_task_group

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
