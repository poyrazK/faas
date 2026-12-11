from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="RepairSubmissionReport")


@_attrs_define
class RepairSubmissionReport:
    """A pushed fix requires branch and fix_commit together. For Gregale publication, provide validation_run_id and omit
    both.

    """

    validation_run_id: str | Unset = UNSET
    """Supply a verified hosted run instead of local evidence."""
    branch: str | Unset = UNSET
    fix_commit: str | Unset = UNSET
    tested_source_tree: str | Unset = UNSET
    local_http_status: int | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        validation_run_id = self.validation_run_id

        branch = self.branch

        fix_commit = self.fix_commit

        tested_source_tree = self.tested_source_tree

        local_http_status = self.local_http_status

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update({})
        if validation_run_id is not UNSET:
            field_dict["validation_run_id"] = validation_run_id
        if branch is not UNSET:
            field_dict["branch"] = branch
        if fix_commit is not UNSET:
            field_dict["fix_commit"] = fix_commit
        if tested_source_tree is not UNSET:
            field_dict["tested_source_tree"] = tested_source_tree
        if local_http_status is not UNSET:
            field_dict["local_http_status"] = local_http_status

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        validation_run_id = d.pop("validation_run_id", UNSET)

        branch = d.pop("branch", UNSET)

        fix_commit = d.pop("fix_commit", UNSET)

        tested_source_tree = d.pop("tested_source_tree", UNSET)

        local_http_status = d.pop("local_http_status", UNSET)

        repair_submission_report = cls(
            validation_run_id=validation_run_id,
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
