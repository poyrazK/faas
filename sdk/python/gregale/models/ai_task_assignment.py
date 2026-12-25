from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.ai_task_assignment_arm import AITaskAssignmentArm, check_ai_task_assignment_arm

T = TypeVar("T", bound="AITaskAssignment")


@_attrs_define
class AITaskAssignment:
    """The arm a task was assigned to in a study."""

    task_id: UUID
    trace_id: str
    route_id: UUID
    arm: AITaskAssignmentArm
    started_at: datetime.datetime
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        task_id = str(self.task_id)

        trace_id = self.trace_id

        route_id = str(self.route_id)

        arm: str = self.arm

        started_at = self.started_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "task_id": task_id,
                "trace_id": trace_id,
                "route_id": route_id,
                "arm": arm,
                "started_at": started_at,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        task_id = UUID(d.pop("task_id"))

        trace_id = d.pop("trace_id")

        route_id = UUID(d.pop("route_id"))

        arm = check_ai_task_assignment_arm(d.pop("arm"))

        started_at = datetime.datetime.fromisoformat(d.pop("started_at"))

        ai_task_assignment = cls(
            task_id=task_id,
            trace_id=trace_id,
            route_id=route_id,
            arm=arm,
            started_at=started_at,
        )

        ai_task_assignment.additional_properties = d
        return ai_task_assignment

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
