from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.preview_configuration_retry_response_status import (
    PreviewConfigurationRetryResponseStatus,
    check_preview_configuration_retry_response_status,
)

T = TypeVar("T", bound="PreviewConfigurationRetryResponse")


@_attrs_define
class PreviewConfigurationRetryResponse:
    """The result of a preview setup retry for the pinned PR revision."""

    root_slug: str
    commit_sha: str
    status: PreviewConfigurationRetryResponseStatus
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        root_slug = self.root_slug

        commit_sha = self.commit_sha

        status: str = self.status

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "root_slug": root_slug,
                "commit_sha": commit_sha,
                "status": status,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        root_slug = d.pop("root_slug")

        commit_sha = d.pop("commit_sha")

        status = check_preview_configuration_retry_response_status(d.pop("status"))

        preview_configuration_retry_response = cls(
            root_slug=root_slug,
            commit_sha=commit_sha,
            status=status,
        )

        preview_configuration_retry_response.additional_properties = d
        return preview_configuration_retry_response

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
