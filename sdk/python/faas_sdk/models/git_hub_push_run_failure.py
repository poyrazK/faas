from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.git_hub_push_failed_job import GitHubPushFailedJob


T = TypeVar("T", bound="GitHubPushRunFailure")


@_attrs_define
class GitHubPushRunFailure:
    """Available job evidence from the selected failed GitHub Actions attempt."""

    jobs: list[GitHubPushFailedJob]
    truncated: bool | Unset = UNSET
    """ Additional jobs may be available on GitHub. """
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        jobs = []
        for jobs_item_data in self.jobs:
            jobs_item = jobs_item_data.to_dict()
            jobs.append(jobs_item)

        truncated = self.truncated

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "jobs": jobs,
            }
        )
        if truncated is not UNSET:
            field_dict["truncated"] = truncated

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.git_hub_push_failed_job import GitHubPushFailedJob

        d = dict(src_dict)
        jobs = []
        _jobs = d.pop("jobs")
        for jobs_item_data in _jobs:
            jobs_item = GitHubPushFailedJob.from_dict(jobs_item_data)

            jobs.append(jobs_item)

        truncated = d.pop("truncated", UNSET)

        git_hub_push_run_failure = cls(
            jobs=jobs,
            truncated=truncated,
        )

        git_hub_push_run_failure.additional_properties = d
        return git_hub_push_run_failure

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
