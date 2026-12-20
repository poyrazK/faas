from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="AITaskFallbackGroup")


@_attrs_define
class AITaskFallbackGroup:
    """Exclusive task bucket. Passes require a completed task and positive app verdict. Recorded spend includes all
    positions and failed work.

    """

    tasks: int
    passed: int
    unreported: int
    """Assigned tasks still lacking an outcome including overdue reports."""
    recorded_millicents: int
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        tasks = self.tasks

        passed = self.passed

        unreported = self.unreported

        recorded_millicents = self.recorded_millicents

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "tasks": tasks,
                "passed": passed,
                "unreported": unreported,
                "recorded_millicents": recorded_millicents,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        tasks = d.pop("tasks")

        passed = d.pop("passed")

        unreported = d.pop("unreported")

        recorded_millicents = d.pop("recorded_millicents")

        ai_task_fallback_group = cls(
            tasks=tasks,
            passed=passed,
            unreported=unreported,
            recorded_millicents=recorded_millicents,
        )

        ai_task_fallback_group.additional_properties = d
        return ai_task_fallback_group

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
