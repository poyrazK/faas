from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="GitHubPushFailedJob")


@_attrs_define
class GitHubPushFailedJob:
    """The failed job and first failing step reported for a push workflow."""

    id: str
    name: str
    conclusion: str
    url: str
    """GitHub link for this exact job."""
    failed_step: str | Unset = UNSET
    """The first failed or timed-out step if GitHub reported one."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = self.id

        name = self.name

        conclusion = self.conclusion

        url = self.url

        failed_step = self.failed_step

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "name": name,
                "conclusion": conclusion,
                "url": url,
            }
        )
        if failed_step is not UNSET:
            field_dict["failed_step"] = failed_step

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        id = d.pop("id")

        name = d.pop("name")

        conclusion = d.pop("conclusion")

        url = d.pop("url")

        failed_step = d.pop("failed_step", UNSET)

        git_hub_push_failed_job = cls(
            id=id,
            name=name,
            conclusion=conclusion,
            url=url,
            failed_step=failed_step,
        )

        git_hub_push_failed_job.additional_properties = d
        return git_hub_push_failed_job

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
