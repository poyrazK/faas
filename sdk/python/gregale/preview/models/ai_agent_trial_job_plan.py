from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.ai_agent_trial_request import AIAgentTrialRequest
    from ..models.ai_agent_trial_target import AIAgentTrialTarget
    from ..models.ai_task_agent_pins import AITaskAgentPins


T = TypeVar("T", bound="AIAgentTrialJobPlan")


@_attrs_define
class AIAgentTrialJobPlan:
    request: AIAgentTrialRequest
    """Request to prepare an agent trial against the app's task routes."""
    pins: AITaskAgentPins
    """Agent build pins that a rollout's canary split is held to."""
    control: AIAgentTrialTarget
    """Model target one arm of an agent trial runs against."""
    candidate: AIAgentTrialTarget
    """Model target one arm of an agent trial runs against."""
    prompt_sha256: str
    schema_sha256: str
    recipe_sha256: str
    max_calls: int
    max_millicents: int
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        request = self.request.to_dict()

        pins = self.pins.to_dict()

        control = self.control.to_dict()

        candidate = self.candidate.to_dict()

        prompt_sha256 = self.prompt_sha256

        schema_sha256 = self.schema_sha256

        recipe_sha256 = self.recipe_sha256

        max_calls = self.max_calls

        max_millicents = self.max_millicents

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "request": request,
                "pins": pins,
                "control": control,
                "candidate": candidate,
                "prompt_sha256": prompt_sha256,
                "schema_sha256": schema_sha256,
                "recipe_sha256": recipe_sha256,
                "max_calls": max_calls,
                "max_millicents": max_millicents,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.ai_agent_trial_request import AIAgentTrialRequest
        from ..models.ai_agent_trial_target import AIAgentTrialTarget
        from ..models.ai_task_agent_pins import AITaskAgentPins

        d = dict(src_dict)
        request = AIAgentTrialRequest.from_dict(d.pop("request"))

        pins = AITaskAgentPins.from_dict(d.pop("pins"))

        control = AIAgentTrialTarget.from_dict(d.pop("control"))

        candidate = AIAgentTrialTarget.from_dict(d.pop("candidate"))

        prompt_sha256 = d.pop("prompt_sha256")

        schema_sha256 = d.pop("schema_sha256")

        recipe_sha256 = d.pop("recipe_sha256")

        max_calls = d.pop("max_calls")

        max_millicents = d.pop("max_millicents")

        ai_agent_trial_job_plan = cls(
            request=request,
            pins=pins,
            control=control,
            candidate=candidate,
            prompt_sha256=prompt_sha256,
            schema_sha256=schema_sha256,
            recipe_sha256=recipe_sha256,
            max_calls=max_calls,
            max_millicents=max_millicents,
        )

        ai_agent_trial_job_plan.additional_properties = d
        return ai_agent_trial_job_plan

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
