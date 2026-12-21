from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.ai_agent_trial_arm_trials_type_0_item_status import (
    AIAgentTrialArmTrialsType0ItemStatus,
    check_ai_agent_trial_arm_trials_type_0_item_status,
)

if TYPE_CHECKING:
    from ..models.ai_agent_trial_arm_trials_type_0_item_steps_item import AIAgentTrialArmTrialsType0ItemStepsItem


T = TypeVar("T", bound="AIAgentTrialArmTrialsType0Item")


@_attrs_define
class AIAgentTrialArmTrialsType0Item:
    case: str
    repeat: int
    status: AIAgentTrialArmTrialsType0ItemStatus
    steps: list[AIAgentTrialArmTrialsType0ItemStepsItem]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        case = self.case

        repeat = self.repeat

        status: str = self.status

        steps = []
        for steps_item_data in self.steps:
            steps_item = steps_item_data.to_dict()
            steps.append(steps_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "case": case,
                "repeat": repeat,
                "status": status,
                "steps": steps,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.ai_agent_trial_arm_trials_type_0_item_steps_item import AIAgentTrialArmTrialsType0ItemStepsItem

        d = dict(src_dict)
        case = d.pop("case")

        repeat = d.pop("repeat")

        status = check_ai_agent_trial_arm_trials_type_0_item_status(d.pop("status"))

        steps = []
        _steps = d.pop("steps")
        for steps_item_data in _steps:
            steps_item = AIAgentTrialArmTrialsType0ItemStepsItem.from_dict(steps_item_data)

            steps.append(steps_item)

        ai_agent_trial_arm_trials_type_0_item = cls(
            case=case,
            repeat=repeat,
            status=status,
            steps=steps,
        )

        ai_agent_trial_arm_trials_type_0_item.additional_properties = d
        return ai_agent_trial_arm_trials_type_0_item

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
