from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.preview_inspection_replay_method import (
    PreviewInspectionReplayMethod,
    check_preview_inspection_replay_method,
)

T = TypeVar("T", bound="PreviewInspectionReplay")


@_attrs_define
class PreviewInspectionReplay:
    """Replay evidence from a bounded request to the selected preview workload."""

    app: str
    """Production app at the preview root."""
    pr_number: int
    deployment_id: str
    method: PreviewInspectionReplayMethod
    path: str
    workload: str
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app = self.app

        pr_number = self.pr_number

        deployment_id = self.deployment_id

        method: str = self.method

        path = self.path

        workload = self.workload

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app": app,
                "pr_number": pr_number,
                "deployment_id": deployment_id,
                "method": method,
                "path": path,
                "workload": workload,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        app = d.pop("app")

        pr_number = d.pop("pr_number")

        deployment_id = d.pop("deployment_id")

        method = check_preview_inspection_replay_method(d.pop("method"))

        path = d.pop("path")

        workload = d.pop("workload")

        preview_inspection_replay = cls(
            app=app,
            pr_number=pr_number,
            deployment_id=deployment_id,
            method=method,
            path=path,
            workload=workload,
        )

        preview_inspection_replay.additional_properties = d
        return preview_inspection_replay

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
