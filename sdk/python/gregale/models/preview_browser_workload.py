from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="PreviewBrowserWorkload")


@_attrs_define
class PreviewBrowserWorkload:
    """Exact preview workload selected for a browser run."""

    workload: str
    parent_app: str
    preview: str
    deployment_id: str
    commit_sha: str
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        workload = self.workload

        parent_app = self.parent_app

        preview = self.preview

        deployment_id = self.deployment_id

        commit_sha = self.commit_sha

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "workload": workload,
                "parent_app": parent_app,
                "preview": preview,
                "deployment_id": deployment_id,
                "commit_sha": commit_sha,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        workload = d.pop("workload")

        parent_app = d.pop("parent_app")

        preview = d.pop("preview")

        deployment_id = d.pop("deployment_id")

        commit_sha = d.pop("commit_sha")

        preview_browser_workload = cls(
            workload=workload,
            parent_app=parent_app,
            preview=preview,
            deployment_id=deployment_id,
            commit_sha=commit_sha,
        )

        preview_browser_workload.additional_properties = d
        return preview_browser_workload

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
