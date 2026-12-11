from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.preview_production_candidate import PreviewProductionCandidate


T = TypeVar("T", bound="PreviewProductionHandoff")


@_attrs_define
class PreviewProductionHandoff:
    """A verified preview and its proposed production release handoff."""

    preview: str
    app: str
    app_id: str
    repository: str
    pr_number: int
    preview_commit_sha: str
    status: str
    summary: str
    review_url: str | Unset = UNSET
    preview_retired: bool | Unset = UNSET
    preview_deployment_id: str | Unset = UNSET
    preview_verified_at: datetime.datetime | Unset = UNSET
    preview_browser_check_id: str | Unset = UNSET
    production_branch: str | Unset = UNSET
    merge_commit_sha: str | Unset = UNSET
    candidate: PreviewProductionCandidate | Unset = UNSET
    """The immutable candidate selected for promotion after preview verification."""
    preview_verification_path_matches: bool | Unset = UNSET
    """The requested verification_path has a retained passing check for the exact preview release."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        preview = self.preview

        app = self.app

        app_id = self.app_id

        repository = self.repository

        pr_number = self.pr_number

        preview_commit_sha = self.preview_commit_sha

        status = self.status

        summary = self.summary

        review_url = self.review_url

        preview_retired = self.preview_retired

        preview_deployment_id = self.preview_deployment_id

        preview_verified_at: str | Unset = UNSET
        if not isinstance(self.preview_verified_at, Unset):
            preview_verified_at = self.preview_verified_at.isoformat()

        preview_browser_check_id = self.preview_browser_check_id

        production_branch = self.production_branch

        merge_commit_sha = self.merge_commit_sha

        candidate: dict[str, Any] | Unset = UNSET
        if not isinstance(self.candidate, Unset):
            candidate = self.candidate.to_dict()

        preview_verification_path_matches = self.preview_verification_path_matches

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "preview": preview,
                "app": app,
                "app_id": app_id,
                "repository": repository,
                "pr_number": pr_number,
                "preview_commit_sha": preview_commit_sha,
                "status": status,
                "summary": summary,
            }
        )
        if review_url is not UNSET:
            field_dict["review_url"] = review_url
        if preview_retired is not UNSET:
            field_dict["preview_retired"] = preview_retired
        if preview_deployment_id is not UNSET:
            field_dict["preview_deployment_id"] = preview_deployment_id
        if preview_verified_at is not UNSET:
            field_dict["preview_verified_at"] = preview_verified_at
        if preview_browser_check_id is not UNSET:
            field_dict["preview_browser_check_id"] = preview_browser_check_id
        if production_branch is not UNSET:
            field_dict["production_branch"] = production_branch
        if merge_commit_sha is not UNSET:
            field_dict["merge_commit_sha"] = merge_commit_sha
        if candidate is not UNSET:
            field_dict["candidate"] = candidate
        if preview_verification_path_matches is not UNSET:
            field_dict["preview_verification_path_matches"] = preview_verification_path_matches

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.preview_production_candidate import PreviewProductionCandidate

        d = dict(src_dict)
        preview = d.pop("preview")

        app = d.pop("app")

        app_id = d.pop("app_id")

        repository = d.pop("repository")

        pr_number = d.pop("pr_number")

        preview_commit_sha = d.pop("preview_commit_sha")

        status = d.pop("status")

        summary = d.pop("summary")

        review_url = d.pop("review_url", UNSET)

        preview_retired = d.pop("preview_retired", UNSET)

        preview_deployment_id = d.pop("preview_deployment_id", UNSET)

        _preview_verified_at = d.pop("preview_verified_at", UNSET)
        preview_verified_at: datetime.datetime | Unset
        if isinstance(_preview_verified_at, Unset):
            preview_verified_at = UNSET
        else:
            preview_verified_at = datetime.datetime.fromisoformat(_preview_verified_at)

        preview_browser_check_id = d.pop("preview_browser_check_id", UNSET)

        production_branch = d.pop("production_branch", UNSET)

        merge_commit_sha = d.pop("merge_commit_sha", UNSET)

        _candidate = d.pop("candidate", UNSET)
        candidate: PreviewProductionCandidate | Unset
        if isinstance(_candidate, Unset):
            candidate = UNSET
        else:
            candidate = PreviewProductionCandidate.from_dict(_candidate)

        preview_verification_path_matches = d.pop("preview_verification_path_matches", UNSET)

        preview_production_handoff = cls(
            preview=preview,
            app=app,
            app_id=app_id,
            repository=repository,
            pr_number=pr_number,
            preview_commit_sha=preview_commit_sha,
            status=status,
            summary=summary,
            review_url=review_url,
            preview_retired=preview_retired,
            preview_deployment_id=preview_deployment_id,
            preview_verified_at=preview_verified_at,
            preview_browser_check_id=preview_browser_check_id,
            production_branch=production_branch,
            merge_commit_sha=merge_commit_sha,
            candidate=candidate,
            preview_verification_path_matches=preview_verification_path_matches,
        )

        preview_production_handoff.additional_properties = d
        return preview_production_handoff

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
