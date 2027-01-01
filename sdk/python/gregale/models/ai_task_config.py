from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="AITaskConfig")


@_attrs_define
class AITaskConfig:
    """Arms and measurement settings of a task study."""

    task_type: str
    control_route: UUID
    candidate_route: UUID
    min_completion_percent: int
    min_quality_percent: int
    max_p95_ms: int
    deadline_minutes: int
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        task_type = self.task_type

        control_route = str(self.control_route)

        candidate_route = str(self.candidate_route)

        min_completion_percent = self.min_completion_percent

        min_quality_percent = self.min_quality_percent

        max_p95_ms = self.max_p95_ms

        deadline_minutes = self.deadline_minutes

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
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        task_type = d.pop("task_type")

        control_route = UUID(d.pop("control_route"))

        candidate_route = UUID(d.pop("candidate_route"))

        min_completion_percent = d.pop("min_completion_percent")

        min_quality_percent = d.pop("min_quality_percent")

        max_p95_ms = d.pop("max_p95_ms")

        deadline_minutes = d.pop("deadline_minutes")

        ai_task_config = cls(
            task_type=task_type,
            control_route=control_route,
            candidate_route=candidate_route,
            min_completion_percent=min_completion_percent,
            min_quality_percent=min_quality_percent,
            max_p95_ms=max_p95_ms,
            deadline_minutes=deadline_minutes,
        )

        ai_task_config.additional_properties = d
        return ai_task_config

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
