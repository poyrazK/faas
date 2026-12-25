from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.ai_task_ci_evidence import AITaskCIEvidence


T = TypeVar("T", bound="AITaskRolloutLaunch")


@_attrs_define
class AITaskRolloutLaunch:
    """Request to launch a task rollout from a reviewed plan."""

    task_type: str
    control_route: UUID
    candidate_route: UUID
    min_completion_percent: int
    min_quality_percent: int
    max_p95_ms: int
    deadline_minutes: int
    deployment_id: UUID
    prompt_id: UUID
    prompt_version: int
    enrollment_minutes: int
    success_rule: str
    max_pass_loss_pp: float | Unset = UNSET
    """Optional maximum drop in passes per 100 assigned tasks. Fixed at launch for observation only."""
    comparison_id: UUID | Unset = UNSET
    ci: AITaskCIEvidence | Unset = UNSET
    """The CI run that passed an approved fixture suite."""
    agent_receipt: str | Unset = UNSET
    """Required instead of ci when agent checks are enabled."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        task_type = self.task_type

        control_route = str(self.control_route)

        candidate_route = str(self.candidate_route)

        min_completion_percent = self.min_completion_percent

        min_quality_percent = self.min_quality_percent

        max_p95_ms = self.max_p95_ms

        deadline_minutes = self.deadline_minutes

        deployment_id = str(self.deployment_id)

        prompt_id = str(self.prompt_id)

        prompt_version = self.prompt_version

        enrollment_minutes = self.enrollment_minutes

        success_rule = self.success_rule

        max_pass_loss_pp = self.max_pass_loss_pp

        comparison_id: str | Unset = UNSET
        if not isinstance(self.comparison_id, Unset):
            comparison_id = str(self.comparison_id)

        ci: dict[str, Any] | Unset = UNSET
        if not isinstance(self.ci, Unset):
            ci = self.ci.to_dict()

        agent_receipt = self.agent_receipt

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "task_type": task_type,
                "control_route": control_route,
                "candidate_route": candidate_route,
                "min_completion_percent": min_completion_percent,
                "min_quality_percent": min_quality_percent,
                "max_p95_ms": max_p95_ms,
                "deadline_minutes": deadline_minutes,
                "deployment_id": deployment_id,
                "prompt_id": prompt_id,
                "prompt_version": prompt_version,
                "enrollment_minutes": enrollment_minutes,
                "success_rule": success_rule,
            }
        )
        if max_pass_loss_pp is not UNSET:
            field_dict["max_pass_loss_pp"] = max_pass_loss_pp
        if comparison_id is not UNSET:
            field_dict["comparison_id"] = comparison_id
        if ci is not UNSET:
            field_dict["ci"] = ci
        if agent_receipt is not UNSET:
            field_dict["agent_receipt"] = agent_receipt

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.ai_task_ci_evidence import AITaskCIEvidence

        d = dict(src_dict)
        task_type = d.pop("task_type")

        control_route = UUID(d.pop("control_route"))

        candidate_route = UUID(d.pop("candidate_route"))

        min_completion_percent = d.pop("min_completion_percent")

        min_quality_percent = d.pop("min_quality_percent")

        max_p95_ms = d.pop("max_p95_ms")

        deadline_minutes = d.pop("deadline_minutes")

        deployment_id = UUID(d.pop("deployment_id"))

        prompt_id = UUID(d.pop("prompt_id"))

        prompt_version = d.pop("prompt_version")

        enrollment_minutes = d.pop("enrollment_minutes")

        success_rule = d.pop("success_rule")

        max_pass_loss_pp = d.pop("max_pass_loss_pp", UNSET)

        _comparison_id = d.pop("comparison_id", UNSET)
        comparison_id: UUID | Unset
        if isinstance(_comparison_id, Unset):
            comparison_id = UNSET
        else:
            comparison_id = UUID(_comparison_id)

        _ci = d.pop("ci", UNSET)
        ci: AITaskCIEvidence | Unset
        if isinstance(_ci, Unset):
            ci = UNSET
        else:
            ci = AITaskCIEvidence.from_dict(_ci)

        agent_receipt = d.pop("agent_receipt", UNSET)

        ai_task_rollout_launch = cls(
            task_type=task_type,
            control_route=control_route,
            candidate_route=candidate_route,
            min_completion_percent=min_completion_percent,
            min_quality_percent=min_quality_percent,
            max_p95_ms=max_p95_ms,
            deadline_minutes=deadline_minutes,
            deployment_id=deployment_id,
            prompt_id=prompt_id,
            prompt_version=prompt_version,
            enrollment_minutes=enrollment_minutes,
            success_rule=success_rule,
            max_pass_loss_pp=max_pass_loss_pp,
            comparison_id=comparison_id,
            ci=ci,
            agent_receipt=agent_receipt,
        )

        ai_task_rollout_launch.additional_properties = d
        return ai_task_rollout_launch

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
