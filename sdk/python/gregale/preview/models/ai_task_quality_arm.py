from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="AITaskQualityArm")


@_attrs_define
class AITaskQualityArm:
    """Quality and cost measured for one arm of a task study or rollout."""

    tasks: int
    passed: int
    pass_percent: float | None
    """Quality passes per 100 assigned tasks."""
    millicents_per_pass: int | None
    """All measured AI spend divided by quality passes, in whole millicents."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        tasks = self.tasks

        passed = self.passed

        pass_percent: float | None
        pass_percent = self.pass_percent

        millicents_per_pass: int | None
        millicents_per_pass = self.millicents_per_pass

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "tasks": tasks,
                "passed": passed,
                "pass_percent": pass_percent,
                "millicents_per_pass": millicents_per_pass,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        tasks = d.pop("tasks")

        passed = d.pop("passed")

        def _parse_pass_percent(data: object) -> float | None:
            if data is None:
                return data
            return cast(float | None, data)

        pass_percent = _parse_pass_percent(d.pop("pass_percent"))

        def _parse_millicents_per_pass(data: object) -> int | None:
            if data is None:
                return data
            return cast(int | None, data)

        millicents_per_pass = _parse_millicents_per_pass(d.pop("millicents_per_pass"))

        ai_task_quality_arm = cls(
            tasks=tasks,
            passed=passed,
            pass_percent=pass_percent,
            millicents_per_pass=millicents_per_pass,
        )

        ai_task_quality_arm.additional_properties = d
        return ai_task_quality_arm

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
