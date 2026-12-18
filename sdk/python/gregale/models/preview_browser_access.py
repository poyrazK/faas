from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="PreviewBrowserAccess")


@_attrs_define
class PreviewBrowserAccess:
    """A short-lived access grant scoped to one preview workload release."""

    workload: str
    parent_app: str
    preview: str
    deployment_id: str
    commit_sha: str
    access_url: str
    probe_path: str | Unset = UNSET
    """App-relative path for the exact deployment identity probe."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        workload = self.workload

        parent_app = self.parent_app

        preview = self.preview

        deployment_id = self.deployment_id

        commit_sha = self.commit_sha

        access_url = self.access_url

        probe_path = self.probe_path

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "workload": workload,
                "parent_app": parent_app,
                "preview": preview,
                "deployment_id": deployment_id,
                "commit_sha": commit_sha,
                "access_url": access_url,
            }
        )
        if probe_path is not UNSET:
            field_dict["probe_path"] = probe_path

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        workload = d.pop("workload")

        parent_app = d.pop("parent_app")

        preview = d.pop("preview")

        deployment_id = d.pop("deployment_id")

        commit_sha = d.pop("commit_sha")

        access_url = d.pop("access_url")

        probe_path = d.pop("probe_path", UNSET)

        preview_browser_access = cls(
            workload=workload,
            parent_app=parent_app,
            preview=preview,
            deployment_id=deployment_id,
            commit_sha=commit_sha,
            access_url=access_url,
            probe_path=probe_path,
        )

        preview_browser_access.additional_properties = d
        return preview_browser_access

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
