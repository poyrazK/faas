from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="AIAgentTrialArmTrialsType0ItemStepsItem")


@_attrs_define
class AIAgentTrialArmTrialsType0ItemStepsItem:
    step: int
    action: str
    simulated_writes: int
    reason: str
    arguments: str | Unset = UNSET
    served_model: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        step = self.step

        action = self.action

        simulated_writes = self.simulated_writes

        reason = self.reason

        arguments = self.arguments

        served_model = self.served_model

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "step": step,
                "action": action,
                "simulated_writes": simulated_writes,
                "reason": reason,
            }
        )
        if arguments is not UNSET:
            field_dict["arguments"] = arguments
        if served_model is not UNSET:
            field_dict["served_model"] = served_model

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        step = d.pop("step")

        action = d.pop("action")

        simulated_writes = d.pop("simulated_writes")

        reason = d.pop("reason")

        arguments = d.pop("arguments", UNSET)

        served_model = d.pop("served_model", UNSET)

        ai_agent_trial_arm_trials_type_0_item_steps_item = cls(
            step=step,
            action=action,
            simulated_writes=simulated_writes,
            reason=reason,
            arguments=arguments,
            served_model=served_model,
        )

        ai_agent_trial_arm_trials_type_0_item_steps_item.additional_properties = d
        return ai_agent_trial_arm_trials_type_0_item_steps_item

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
