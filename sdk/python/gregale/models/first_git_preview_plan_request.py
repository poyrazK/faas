from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="FirstGitPreviewPlanRequest")


@_attrs_define
class FirstGitPreviewPlanRequest:
    """Provide exactly one GitHub source selector."""

    pull_request: str | Unset = UNSET
    repository_url: str | Unset = UNSET
    """Preview the default branch of a connected repository."""
    source_root: str | Unset = UNSET
    check_path: str | Unset = UNSET
    start_command: str | Unset = UNSET
    """Start command to pin after a plan was refused with start_command_required. It becomes the app's start
    command."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        pull_request = self.pull_request

        repository_url = self.repository_url

        source_root = self.source_root

        check_path = self.check_path

        start_command = self.start_command

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update({})
        if pull_request is not UNSET:
            field_dict["pull_request"] = pull_request
        if repository_url is not UNSET:
            field_dict["repository_url"] = repository_url
        if source_root is not UNSET:
            field_dict["source_root"] = source_root
        if check_path is not UNSET:
            field_dict["check_path"] = check_path
        if start_command is not UNSET:
            field_dict["start_command"] = start_command

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        pull_request = d.pop("pull_request", UNSET)

        repository_url = d.pop("repository_url", UNSET)

        source_root = d.pop("source_root", UNSET)

        check_path = d.pop("check_path", UNSET)

        start_command = d.pop("start_command", UNSET)

        first_git_preview_plan_request = cls(
            pull_request=pull_request,
            repository_url=repository_url,
            source_root=source_root,
            check_path=check_path,
            start_command=start_command,
        )

        first_git_preview_plan_request.additional_properties = d
        return first_git_preview_plan_request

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
