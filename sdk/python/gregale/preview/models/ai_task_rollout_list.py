from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.ai_task_rollout import AITaskRollout


T = TypeVar("T", bound="AITaskRolloutList")


@_attrs_define
class AITaskRolloutList:
    """Task rollouts of an app."""

    items: list[AITaskRollout]
    planner_enabled: bool | Unset = UNSET
    agent_checks_enabled: bool | Unset = UNSET
    agent_trials_enabled: bool | Unset = UNSET
    quality_cost_enabled: bool | Unset = UNSET
    fallback_analysis_enabled: bool | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        items = []
        for items_item_data in self.items:
            items_item = items_item_data.to_dict()
            items.append(items_item)

        planner_enabled = self.planner_enabled

        agent_checks_enabled = self.agent_checks_enabled

        agent_trials_enabled = self.agent_trials_enabled

        quality_cost_enabled = self.quality_cost_enabled

        fallback_analysis_enabled = self.fallback_analysis_enabled

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "items": items,
            }
        )
        if planner_enabled is not UNSET:
            field_dict["planner_enabled"] = planner_enabled
        if agent_checks_enabled is not UNSET:
            field_dict["agent_checks_enabled"] = agent_checks_enabled
        if agent_trials_enabled is not UNSET:
            field_dict["agent_trials_enabled"] = agent_trials_enabled
        if quality_cost_enabled is not UNSET:
            field_dict["quality_cost_enabled"] = quality_cost_enabled
        if fallback_analysis_enabled is not UNSET:
            field_dict["fallback_analysis_enabled"] = fallback_analysis_enabled

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.ai_task_rollout import AITaskRollout

        d = dict(src_dict)
        items = []
        _items = d.pop("items")
        for items_item_data in _items:
            items_item = AITaskRollout.from_dict(items_item_data)

            items.append(items_item)

        planner_enabled = d.pop("planner_enabled", UNSET)

        agent_checks_enabled = d.pop("agent_checks_enabled", UNSET)

        agent_trials_enabled = d.pop("agent_trials_enabled", UNSET)

        quality_cost_enabled = d.pop("quality_cost_enabled", UNSET)

        fallback_analysis_enabled = d.pop("fallback_analysis_enabled", UNSET)

        ai_task_rollout_list = cls(
            items=items,
            planner_enabled=planner_enabled,
            agent_checks_enabled=agent_checks_enabled,
            agent_trials_enabled=agent_trials_enabled,
            quality_cost_enabled=quality_cost_enabled,
            fallback_analysis_enabled=fallback_analysis_enabled,
        )

        ai_task_rollout_list.additional_properties = d
        return ai_task_rollout_list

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
