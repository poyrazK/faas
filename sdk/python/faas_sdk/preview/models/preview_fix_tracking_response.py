from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.preview_fix_tracking_response_publication_status import (
    PreviewFixTrackingResponsePublicationStatus,
    check_preview_fix_tracking_response_publication_status,
)
from ..models.preview_fix_tracking_response_status import (
    PreviewFixTrackingResponseStatus,
    check_preview_fix_tracking_response_status,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="PreviewFixTrackingResponse")


@_attrs_define
class PreviewFixTrackingResponse:
    """The tracked fix revision and current verification of the original preview failure."""

    preview: str
    failed_deployment_id: UUID
    fix_commit_sha: str
    status: PreviewFixTrackingResponseStatus
    fix_deployment_id: UUID | Unset = UNSET
    publication_status: PreviewFixTrackingResponsePublicationStatus | Unset = UNSET
    """Present when automatic publication was approved."""
    github_check_url: str | Unset = UNSET
    """Confirmed GitHub check link once the comparison is published."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        preview = self.preview

        failed_deployment_id = str(self.failed_deployment_id)

        fix_commit_sha = self.fix_commit_sha

        status: str = self.status

        fix_deployment_id: str | Unset = UNSET
        if not isinstance(self.fix_deployment_id, Unset):
            fix_deployment_id = str(self.fix_deployment_id)

        publication_status: str | Unset = UNSET
        if not isinstance(self.publication_status, Unset):
            publication_status = self.publication_status

        github_check_url = self.github_check_url

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "preview": preview,
                "failed_deployment_id": failed_deployment_id,
                "fix_commit_sha": fix_commit_sha,
                "status": status,
            }
        )
        if fix_deployment_id is not UNSET:
            field_dict["fix_deployment_id"] = fix_deployment_id
        if publication_status is not UNSET:
            field_dict["publication_status"] = publication_status
        if github_check_url is not UNSET:
            field_dict["github_check_url"] = github_check_url

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        preview = d.pop("preview")

        failed_deployment_id = UUID(d.pop("failed_deployment_id"))

        fix_commit_sha = d.pop("fix_commit_sha")

        status = check_preview_fix_tracking_response_status(d.pop("status"))

        _fix_deployment_id = d.pop("fix_deployment_id", UNSET)
        fix_deployment_id: UUID | Unset
        if isinstance(_fix_deployment_id, Unset):
            fix_deployment_id = UNSET
        else:
            fix_deployment_id = UUID(_fix_deployment_id)

        _publication_status = d.pop("publication_status", UNSET)
        publication_status: PreviewFixTrackingResponsePublicationStatus | Unset
        if isinstance(_publication_status, Unset):
            publication_status = UNSET
        else:
            publication_status = check_preview_fix_tracking_response_publication_status(_publication_status)

        github_check_url = d.pop("github_check_url", UNSET)

        preview_fix_tracking_response = cls(
            preview=preview,
            failed_deployment_id=failed_deployment_id,
            fix_commit_sha=fix_commit_sha,
            status=status,
            fix_deployment_id=fix_deployment_id,
            publication_status=publication_status,
            github_check_url=github_check_url,
        )

        preview_fix_tracking_response.additional_properties = d
        return preview_fix_tracking_response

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
