from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="RepairSubmissionReport")


@_attrs_define
class RepairSubmissionReport:
    """
    Attributes:
        branch (str):
        fix_commit (str):
        tested_source_tree (str):
        local_http_status (int):
    """

    branch: str
    fix_commit: str
    tested_source_tree: str
    local_http_status: int
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        branch = self.branch

        fix_commit = self.fix_commit

        tested_source_tree = self.tested_source_tree

        local_http_status = self.local_http_status

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "branch": branch,
                "fix_commit": fix_commit,
                "tested_source_tree": tested_source_tree,
                "local_http_status": local_http_status,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        branch = d.pop("branch")

        fix_commit = d.pop("fix_commit")

        tested_source_tree = d.pop("tested_source_tree")

        local_http_status = d.pop("local_http_status")

        repair_submission_report = cls(
            branch=branch,
            fix_commit=fix_commit,
            tested_source_tree=tested_source_tree,
            local_http_status=local_http_status,
        )

        repair_submission_report.additional_properties = d
        return repair_submission_report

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
