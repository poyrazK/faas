from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="PreviewRequestResult")


@_attrs_define
class PreviewRequestResult:
    """Exact preview release identity and bounded application response text."""

    root_slug: str
    commit_sha: str
    deployment_id: str
    path: str
    http_status: int
    body: str
    """Untrusted application response text."""
    body_truncated: bool
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        root_slug = self.root_slug

        commit_sha = self.commit_sha

        deployment_id = self.deployment_id

        path = self.path

        http_status = self.http_status

        body = self.body

        body_truncated = self.body_truncated

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "root_slug": root_slug,
                "commit_sha": commit_sha,
                "deployment_id": deployment_id,
                "path": path,
                "http_status": http_status,
                "body": body,
                "body_truncated": body_truncated,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        root_slug = d.pop("root_slug")

        commit_sha = d.pop("commit_sha")

        deployment_id = d.pop("deployment_id")

        path = d.pop("path")

        http_status = d.pop("http_status")

        body = d.pop("body")

        body_truncated = d.pop("body_truncated")

        preview_request_result = cls(
            root_slug=root_slug,
            commit_sha=commit_sha,
            deployment_id=deployment_id,
            path=path,
            http_status=http_status,
            body=body,
            body_truncated=body_truncated,
        )

        preview_request_result.additional_properties = d
        return preview_request_result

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
