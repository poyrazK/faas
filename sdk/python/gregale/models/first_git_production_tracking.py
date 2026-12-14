from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.first_git_production_tracking_status import (
    FirstGitProductionTrackingStatus,
    check_first_git_production_tracking_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.git_hub_push_release import GitHubPushRelease
    from ..models.promotion_serving_verification import PromotionServingVerification


T = TypeVar("T", bound="FirstGitProductionTracking")


@_attrs_define
class FirstGitProductionTracking:
    """The saved production tracking review, repository binding, or exact push and response evidence."""

    status: FirstGitProductionTrackingStatus
    app: str
    repository: str
    """GitHub repository in owner/name form."""
    branch: str
    head_sha: str
    serving_commit_sha: str
    """Commit that was serving when tracking was reviewed."""
    activation_deployment_id: UUID
    production_url: str
    review_token: str | Unset = UNSET
    review_expires_at: datetime.datetime | Unset = UNSET
    binding_id: str | Unset = UNSET
    enabled_at: datetime.datetime | Unset = UNSET
    release: GitHubPushRelease | Unset = UNSET
    """The release and Actions evidence associated with one exact GitHub push."""
    public_proof: PromotionServingVerification | Unset = UNSET
    """The observed production response and its serving deployment after promotion."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        app = self.app

        repository = self.repository

        branch = self.branch

        head_sha = self.head_sha

        serving_commit_sha = self.serving_commit_sha

        activation_deployment_id = str(self.activation_deployment_id)

        production_url = self.production_url

        review_token = self.review_token

        review_expires_at: str | Unset = UNSET
        if not isinstance(self.review_expires_at, Unset):
            review_expires_at = self.review_expires_at.isoformat()

        binding_id = self.binding_id

        enabled_at: str | Unset = UNSET
        if not isinstance(self.enabled_at, Unset):
            enabled_at = self.enabled_at.isoformat()

        release: dict[str, Any] | Unset = UNSET
        if not isinstance(self.release, Unset):
            release = self.release.to_dict()

        public_proof: dict[str, Any] | Unset = UNSET
        if not isinstance(self.public_proof, Unset):
            public_proof = self.public_proof.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "app": app,
                "repository": repository,
                "branch": branch,
                "head_sha": head_sha,
                "serving_commit_sha": serving_commit_sha,
                "activation_deployment_id": activation_deployment_id,
                "production_url": production_url,
            }
        )
        if review_token is not UNSET:
            field_dict["review_token"] = review_token
        if review_expires_at is not UNSET:
            field_dict["review_expires_at"] = review_expires_at
        if binding_id is not UNSET:
            field_dict["binding_id"] = binding_id
        if enabled_at is not UNSET:
            field_dict["enabled_at"] = enabled_at
        if release is not UNSET:
            field_dict["release"] = release
        if public_proof is not UNSET:
            field_dict["public_proof"] = public_proof

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.git_hub_push_release import GitHubPushRelease
        from ..models.promotion_serving_verification import PromotionServingVerification

        d = dict(src_dict)
        status = check_first_git_production_tracking_status(d.pop("status"))

        app = d.pop("app")

        repository = d.pop("repository")

        branch = d.pop("branch")

        head_sha = d.pop("head_sha")

        serving_commit_sha = d.pop("serving_commit_sha")

        activation_deployment_id = UUID(d.pop("activation_deployment_id"))

        production_url = d.pop("production_url")

        review_token = d.pop("review_token", UNSET)

        _review_expires_at = d.pop("review_expires_at", UNSET)
        review_expires_at: datetime.datetime | Unset
        if isinstance(_review_expires_at, Unset):
            review_expires_at = UNSET
        else:
            review_expires_at = datetime.datetime.fromisoformat(_review_expires_at)

        binding_id = d.pop("binding_id", UNSET)

        _enabled_at = d.pop("enabled_at", UNSET)
        enabled_at: datetime.datetime | Unset
        if isinstance(_enabled_at, Unset):
            enabled_at = UNSET
        else:
            enabled_at = datetime.datetime.fromisoformat(_enabled_at)

        _release = d.pop("release", UNSET)
        release: GitHubPushRelease | Unset
        if isinstance(_release, Unset):
            release = UNSET
        else:
            release = GitHubPushRelease.from_dict(_release)

        _public_proof = d.pop("public_proof", UNSET)
        public_proof: PromotionServingVerification | Unset
        if isinstance(_public_proof, Unset):
            public_proof = UNSET
        else:
            public_proof = PromotionServingVerification.from_dict(_public_proof)

        first_git_production_tracking = cls(
            status=status,
            app=app,
            repository=repository,
            branch=branch,
            head_sha=head_sha,
            serving_commit_sha=serving_commit_sha,
            activation_deployment_id=activation_deployment_id,
            production_url=production_url,
            review_token=review_token,
            review_expires_at=review_expires_at,
            binding_id=binding_id,
            enabled_at=enabled_at,
            release=release,
            public_proof=public_proof,
        )

        first_git_production_tracking.additional_properties = d
        return first_git_production_tracking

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
