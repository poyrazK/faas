from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="FirstGitWorkloadCandidate")


@_attrs_define
class FirstGitWorkloadCandidate:
    """One deployable app directory found in a repository, with its inferred framework and start command."""

    source_root: str
    framework: str
    start_command: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        source_root = self.source_root

        framework = self.framework

        start_command = self.start_command

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "source_root": source_root,
                "framework": framework,
            }
        )
        if start_command is not UNSET:
            field_dict["start_command"] = start_command

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        source_root = d.pop("source_root")

        framework = d.pop("framework")

        start_command = d.pop("start_command", UNSET)

        first_git_workload_candidate = cls(
            source_root=source_root,
            framework=framework,
            start_command=start_command,
        )

        first_git_workload_candidate.additional_properties = d
        return first_git_workload_candidate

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
