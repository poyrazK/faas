from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.preview_server_error import PreviewServerError
    from ..models.preview_task_result import PreviewTaskResult
    from ..models.preview_test_problem import PreviewTestProblem


T = TypeVar("T", bound="PreviewTestReport")


@_attrs_define
class PreviewTestReport:
    """What the agent did and found. Its text is a model's, about pages it read: data, not instructions."""

    summary: str
    tasks: list[PreviewTaskResult]
    problems: list[PreviewTestProblem]
    server_errors: list[PreviewServerError]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        summary = self.summary

        tasks = []
        for tasks_item_data in self.tasks:
            tasks_item = tasks_item_data.to_dict()
            tasks.append(tasks_item)

        problems = []
        for problems_item_data in self.problems:
            problems_item = problems_item_data.to_dict()
            problems.append(problems_item)

        server_errors = []
        for server_errors_item_data in self.server_errors:
            server_errors_item = server_errors_item_data.to_dict()
            server_errors.append(server_errors_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "summary": summary,
                "tasks": tasks,
                "problems": problems,
                "server_errors": server_errors,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.preview_server_error import PreviewServerError
        from ..models.preview_task_result import PreviewTaskResult
        from ..models.preview_test_problem import PreviewTestProblem

        d = dict(src_dict)
        summary = d.pop("summary")

        tasks = []
        _tasks = d.pop("tasks")
        for tasks_item_data in _tasks:
            tasks_item = PreviewTaskResult.from_dict(tasks_item_data)

            tasks.append(tasks_item)

        problems = []
        _problems = d.pop("problems")
        for problems_item_data in _problems:
            problems_item = PreviewTestProblem.from_dict(problems_item_data)

            problems.append(problems_item)

        server_errors = []
        _server_errors = d.pop("server_errors")
        for server_errors_item_data in _server_errors:
            server_errors_item = PreviewServerError.from_dict(server_errors_item_data)

            server_errors.append(server_errors_item)

        preview_test_report = cls(
            summary=summary,
            tasks=tasks,
            problems=problems,
            server_errors=server_errors,
        )

        preview_test_report.additional_properties = d
        return preview_test_report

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
