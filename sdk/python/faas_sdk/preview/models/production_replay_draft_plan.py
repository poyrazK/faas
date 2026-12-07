from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="ProductionReplayDraftPlan")


@_attrs_define
class ProductionReplayDraftPlan:
    """
    Attributes:
        base_branch (str):
        base_commit (str):
        fix_commit (str):
        tested_source_tree (str):
        fixture_sha256 (str):
    """

    base_branch: str
    base_commit: str
    fix_commit: str
    tested_source_tree: str
    fixture_sha256: str
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        base_branch = self.base_branch

        base_commit = self.base_commit

        fix_commit = self.fix_commit

        tested_source_tree = self.tested_source_tree

        fixture_sha256 = self.fixture_sha256

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "base_branch": base_branch,
                "base_commit": base_commit,
                "fix_commit": fix_commit,
                "tested_source_tree": tested_source_tree,
                "fixture_sha256": fixture_sha256,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        base_branch = d.pop("base_branch")

        base_commit = d.pop("base_commit")

        fix_commit = d.pop("fix_commit")

        tested_source_tree = d.pop("tested_source_tree")

        fixture_sha256 = d.pop("fixture_sha256")

        production_replay_draft_plan = cls(
            base_branch=base_branch,
            base_commit=base_commit,
            fix_commit=fix_commit,
            tested_source_tree=tested_source_tree,
            fixture_sha256=fixture_sha256,
        )

        production_replay_draft_plan.additional_properties = d
        return production_replay_draft_plan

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
