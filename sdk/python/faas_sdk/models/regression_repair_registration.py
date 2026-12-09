from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="RegressionRepairRegistration")


@_attrs_define
class RegressionRepairRegistration:
    """Register the original regression and source revision for repair verification."""

    pr_number: int
    fix_commit: str
    base_commit: str
    tested_source_tree: str
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        pr_number = self.pr_number

        fix_commit = self.fix_commit

        base_commit = self.base_commit

        tested_source_tree = self.tested_source_tree

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "pr_number": pr_number,
                "fix_commit": fix_commit,
                "base_commit": base_commit,
                "tested_source_tree": tested_source_tree,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        pr_number = d.pop("pr_number")

        fix_commit = d.pop("fix_commit")

        base_commit = d.pop("base_commit")

        tested_source_tree = d.pop("tested_source_tree")

        regression_repair_registration = cls(
            pr_number=pr_number,
            fix_commit=fix_commit,
            base_commit=base_commit,
            tested_source_tree=tested_source_tree,
        )

        regression_repair_registration.additional_properties = d
        return regression_repair_registration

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
