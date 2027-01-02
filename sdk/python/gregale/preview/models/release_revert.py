from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="ReleaseRevert")


@_attrs_define
class ReleaseRevert:
    """The draft pull request that undoes a change."""

    commit_sha: str
    pull_request: int
    url: str
    branch: str
    base_branch: str
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        commit_sha = self.commit_sha

        pull_request = self.pull_request

        url = self.url

        branch = self.branch

        base_branch = self.base_branch

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "commit_sha": commit_sha,
                "pull_request": pull_request,
                "url": url,
                "branch": branch,
                "base_branch": base_branch,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        commit_sha = d.pop("commit_sha")

        pull_request = d.pop("pull_request")

        url = d.pop("url")

        branch = d.pop("branch")

        base_branch = d.pop("base_branch")

        release_revert = cls(
            commit_sha=commit_sha,
            pull_request=pull_request,
            url=url,
            branch=branch,
            base_branch=base_branch,
        )

        release_revert.additional_properties = d
        return release_revert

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
