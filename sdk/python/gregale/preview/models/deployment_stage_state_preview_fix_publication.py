from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="DeploymentStageStatePreviewFixPublication")


@_attrs_define
class DeploymentStageStatePreviewFixPublication:
    """Publication attempt and status of the preview fix comparison."""

    status: str | Unset = UNSET
    attempt_id: str | Unset = UNSET
    github_check_url: str | Unset = UNSET
    published_at: datetime.datetime | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status = self.status

        attempt_id = self.attempt_id

        github_check_url = self.github_check_url

        published_at: str | Unset = UNSET
        if not isinstance(self.published_at, Unset):
            published_at = self.published_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update({})
        if status is not UNSET:
            field_dict["status"] = status
        if attempt_id is not UNSET:
            field_dict["attempt_id"] = attempt_id
        if github_check_url is not UNSET:
            field_dict["github_check_url"] = github_check_url
        if published_at is not UNSET:
            field_dict["published_at"] = published_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        status = d.pop("status", UNSET)

        attempt_id = d.pop("attempt_id", UNSET)

        github_check_url = d.pop("github_check_url", UNSET)

        _published_at = d.pop("published_at", UNSET)
        published_at: datetime.datetime | Unset
        if isinstance(_published_at, Unset):
            published_at = UNSET
        else:
            published_at = datetime.datetime.fromisoformat(_published_at)

        deployment_stage_state_preview_fix_publication = cls(
            status=status,
            attempt_id=attempt_id,
            github_check_url=github_check_url,
            published_at=published_at,
        )

        deployment_stage_state_preview_fix_publication.additional_properties = d
        return deployment_stage_state_preview_fix_publication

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
