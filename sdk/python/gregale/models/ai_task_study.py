from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="AITaskStudy")


@_attrs_define
class AITaskStudy:
    """A task study and its current state."""

    task_type: str
    control_route: UUID
    candidate_route: UUID
    min_completion_percent: int
    min_quality_percent: int
    max_p95_ms: int
    deadline_minutes: int
    id: UUID
    created_at: datetime.datetime
    routes_current: bool
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        task_type = self.task_type

        control_route = str(self.control_route)

        candidate_route = str(self.candidate_route)

        min_completion_percent = self.min_completion_percent

        min_quality_percent = self.min_quality_percent

        max_p95_ms = self.max_p95_ms

        deadline_minutes = self.deadline_minutes

        id = str(self.id)

        created_at = self.created_at.isoformat()

        routes_current = self.routes_current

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
                "id": id,
                "created_at": created_at,
                "routes_current": routes_current,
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

        id = UUID(d.pop("id"))

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        routes_current = d.pop("routes_current")

        ai_task_study = cls(
            task_type=task_type,
            control_route=control_route,
            candidate_route=candidate_route,
            min_completion_percent=min_completion_percent,
            min_quality_percent=min_quality_percent,
            max_p95_ms=max_p95_ms,
            deadline_minutes=deadline_minutes,
            id=id,
            created_at=created_at,
            routes_current=routes_current,
        )

        ai_task_study.additional_properties = d
        return ai_task_study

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
