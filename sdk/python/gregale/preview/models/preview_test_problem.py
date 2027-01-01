from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.preview_test_problem_severity import PreviewTestProblemSeverity, check_preview_test_problem_severity
from ..types import UNSET, Unset

T = TypeVar("T", bound="PreviewTestProblem")


@_attrs_define
class PreviewTestProblem:
    """One thing that broke, and how to see it again."""

    title: str
    severity: PreviewTestProblemSeverity
    steps: list[str]
    page: str | Unset = UNSET
    expected: str | Unset = UNSET
    actual: str | Unset = UNSET
    picture: int | Unset = UNSET
    """The number of its screenshot; absent without one."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        title = self.title

        severity: str = self.severity

        steps = self.steps

        page = self.page

        expected = self.expected

        actual = self.actual

        picture = self.picture

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "title": title,
                "severity": severity,
                "steps": steps,
            }
        )
        if page is not UNSET:
            field_dict["page"] = page
        if expected is not UNSET:
            field_dict["expected"] = expected
        if actual is not UNSET:
            field_dict["actual"] = actual
        if picture is not UNSET:
            field_dict["picture"] = picture

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        title = d.pop("title")

        severity = check_preview_test_problem_severity(d.pop("severity"))

        steps = cast(list[str], d.pop("steps"))

        page = d.pop("page", UNSET)

        expected = d.pop("expected", UNSET)

        actual = d.pop("actual", UNSET)

        picture = d.pop("picture", UNSET)

        preview_test_problem = cls(
            title=title,
            severity=severity,
            steps=steps,
            page=page,
            expected=expected,
            actual=actual,
            picture=picture,
        )

        preview_test_problem.additional_properties = d
        return preview_test_problem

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
