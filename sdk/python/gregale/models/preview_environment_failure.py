from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="PreviewEnvironmentFailure")


@_attrs_define
class PreviewEnvironmentFailure:
    """A recorded setup, workload deployment, or application response failure."""

    stage: str
    workload: str | Unset = UNSET
    parent_app: str | Unset = UNSET
    deployment_id: str | Unset = UNSET
    commit_sha: str | Unset = UNSET
    """Commit deployed by the failing workload."""
    logs_url: str | Unset = UNSET
    """Dashboard link to the exact deployment and its logs."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        stage = self.stage

        workload = self.workload

        parent_app = self.parent_app

        deployment_id = self.deployment_id

        commit_sha = self.commit_sha

        logs_url = self.logs_url

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "stage": stage,
            }
        )
        if workload is not UNSET:
            field_dict["workload"] = workload
        if parent_app is not UNSET:
            field_dict["parent_app"] = parent_app
        if deployment_id is not UNSET:
            field_dict["deployment_id"] = deployment_id
        if commit_sha is not UNSET:
            field_dict["commit_sha"] = commit_sha
        if logs_url is not UNSET:
            field_dict["logs_url"] = logs_url

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        stage = d.pop("stage")

        workload = d.pop("workload", UNSET)

        parent_app = d.pop("parent_app", UNSET)

        deployment_id = d.pop("deployment_id", UNSET)

        commit_sha = d.pop("commit_sha", UNSET)

        logs_url = d.pop("logs_url", UNSET)

        preview_environment_failure = cls(
            stage=stage,
            workload=workload,
            parent_app=parent_app,
            deployment_id=deployment_id,
            commit_sha=commit_sha,
            logs_url=logs_url,
        )

        preview_environment_failure.additional_properties = d
        return preview_environment_failure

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
