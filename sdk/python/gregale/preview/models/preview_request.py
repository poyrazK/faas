from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="PreviewRequest")


@_attrs_define
class PreviewRequest:
    """An authenticated request for an exact verified preview route."""

    commit_sha: str
    deployment_id: str
    path: str
    """Verified app-relative GET path without query parameters."""
    parent_app: str | Unset = UNSET
    """Production parent app slug when supplied."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        commit_sha = self.commit_sha

        deployment_id = self.deployment_id

        path = self.path

        parent_app = self.parent_app

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "commit_sha": commit_sha,
                "deployment_id": deployment_id,
                "path": path,
            }
        )
        if parent_app is not UNSET:
            field_dict["parent_app"] = parent_app

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        commit_sha = d.pop("commit_sha")

        deployment_id = d.pop("deployment_id")

        path = d.pop("path")

        parent_app = d.pop("parent_app", UNSET)

        preview_request = cls(
            commit_sha=commit_sha,
            deployment_id=deployment_id,
            path=path,
            parent_app=parent_app,
        )

        preview_request.additional_properties = d
        return preview_request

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
