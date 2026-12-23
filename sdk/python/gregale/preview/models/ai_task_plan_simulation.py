from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="AITaskPlanSimulation")


@_attrs_define
class AITaskPlanSimulation:
    trials: int
    clear: int
    control_tasks: int
    candidate_tasks: int
    quality_cost_clear: int | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        trials = self.trials

        clear = self.clear

        control_tasks = self.control_tasks

        candidate_tasks = self.candidate_tasks

        quality_cost_clear = self.quality_cost_clear

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "trials": trials,
                "clear": clear,
                "control_tasks": control_tasks,
                "candidate_tasks": candidate_tasks,
            }
        )
        if quality_cost_clear is not UNSET:
            field_dict["quality_cost_clear"] = quality_cost_clear

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        trials = d.pop("trials")

        clear = d.pop("clear")

        control_tasks = d.pop("control_tasks")

        candidate_tasks = d.pop("candidate_tasks")

        quality_cost_clear = d.pop("quality_cost_clear", UNSET)

        ai_task_plan_simulation = cls(
            trials=trials,
            clear=clear,
            control_tasks=control_tasks,
            candidate_tasks=candidate_tasks,
            quality_cost_clear=quality_cost_clear,
        )

        ai_task_plan_simulation.additional_properties = d
        return ai_task_plan_simulation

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
