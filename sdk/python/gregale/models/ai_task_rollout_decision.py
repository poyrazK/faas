from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.ai_task_rollout_decision_action import AITaskRolloutDecisionAction, check_ai_task_rollout_decision_action

T = TypeVar("T", bound="AITaskRolloutDecision")


@_attrs_define
class AITaskRolloutDecision:
    """Decision to promote, hold or stop a task rollout."""

    action: AITaskRolloutDecisionAction
    revision: int
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        action: str = self.action

        revision = self.revision

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "action": action,
                "revision": revision,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        action = check_ai_task_rollout_decision_action(d.pop("action"))

        revision = d.pop("revision")

        ai_task_rollout_decision = cls(
            action=action,
            revision=revision,
        )

        ai_task_rollout_decision.additional_properties = d
        return ai_task_rollout_decision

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
