from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.first_git_preview_visibility import FirstGitPreviewVisibility, check_first_git_preview_visibility
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.deployment_response_check_result import DeploymentResponseCheckResult
    from ..models.first_git_next_action import FirstGitNextAction
    from ..models.first_git_preview_quota import FirstGitPreviewQuota
    from ..models.first_git_preview_secret_entry import FirstGitPreviewSecretEntry
    from ..models.first_git_production_activation import FirstGitProductionActivation
    from ..models.first_git_production_stage import FirstGitProductionStage
    from ..models.preview_verification_response import PreviewVerificationResponse


T = TypeVar("T", bound="FirstGitPreview")


@_attrs_define
class FirstGitPreview:
    """The current first Git preview state, with its exact deployment and recorded response evidence."""

    status: str
    commit_sha: str
    source_root: str
    framework: str
    start_command: str
    check_path: str
    app: str
    preview_app: str
    visibility: FirstGitPreviewVisibility
    verified: bool
    operation_id: str | Unset = UNSET
    pull_request: str | Unset = UNSET
    repository_url: str | Unset = UNSET
    production: FirstGitProductionStage | Unset = UNSET
    """The production candidate built from the verified first Git preview."""
    activation: FirstGitProductionActivation | Unset = UNSET
    """The review or retained receipt for activating the first public release."""
    quota: FirstGitPreviewQuota | Unset = UNSET
    """The account capacity available to start a first Git preview."""
    current_head_sha: str | Unset = UNSET
    head_status: str | Unset = UNSET
    base_branch: str | Unset = UNSET
    preview_app_limit: int | Unset = UNSET
    start_command_pinned: bool | Unset = UNSET
    """The start command was confirmed in the plan request rather than read from the repository."""
    preview_url: str | Unset = UNSET
    review_url: str | Unset = UNSET
    missing_keys: list[str] | Unset = UNSET
    secret_entry: FirstGitPreviewSecretEntry | Unset = UNSET
    """A signed-in owner handoff for a missing private preview configuration key."""
    review_expires_at: datetime.datetime | Unset = UNSET
    deployment_id: str | Unset = UNSET
    deployment_status: str | Unset = UNSET
    verification: DeploymentResponseCheckResult | Unset = UNSET
    """Ephemeral owner-authorized HTTP evidence; does not establish public ingress access."""
    proof: PreviewVerificationResponse | Unset = UNSET
    """The response check recorded against a specific preview deployment and commit."""
    verification_checked_at: datetime.datetime | Unset = UNSET
    """When the probe in `verification` ran. The saved `proof` keeps its own `checked_at`."""
    automatic_previews: bool | Unset = UNSET
    repository_previews: bool | Unset = UNSET
    next_actions: list[FirstGitNextAction] | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status = self.status

        commit_sha = self.commit_sha

        source_root = self.source_root

        framework = self.framework

        start_command = self.start_command

        check_path = self.check_path

        app = self.app

        preview_app = self.preview_app

        visibility: str = self.visibility

        verified = self.verified

        operation_id = self.operation_id

        pull_request = self.pull_request

        repository_url = self.repository_url

        production: dict[str, Any] | Unset = UNSET
        if not isinstance(self.production, Unset):
            production = self.production.to_dict()

        activation: dict[str, Any] | Unset = UNSET
        if not isinstance(self.activation, Unset):
            activation = self.activation.to_dict()

        quota: dict[str, Any] | Unset = UNSET
        if not isinstance(self.quota, Unset):
            quota = self.quota.to_dict()

        current_head_sha = self.current_head_sha

        head_status = self.head_status

        base_branch = self.base_branch

        preview_app_limit = self.preview_app_limit

        start_command_pinned = self.start_command_pinned

        preview_url = self.preview_url

        review_url = self.review_url

        missing_keys: list[str] | Unset = UNSET
        if not isinstance(self.missing_keys, Unset):
            missing_keys = self.missing_keys

        secret_entry: dict[str, Any] | Unset = UNSET
        if not isinstance(self.secret_entry, Unset):
            secret_entry = self.secret_entry.to_dict()

        review_expires_at: str | Unset = UNSET
        if not isinstance(self.review_expires_at, Unset):
            review_expires_at = self.review_expires_at.isoformat()

        deployment_id = self.deployment_id

        deployment_status = self.deployment_status

        verification: dict[str, Any] | Unset = UNSET
        if not isinstance(self.verification, Unset):
            verification = self.verification.to_dict()

        proof: dict[str, Any] | Unset = UNSET
        if not isinstance(self.proof, Unset):
            proof = self.proof.to_dict()

        verification_checked_at: str | Unset = UNSET
        if not isinstance(self.verification_checked_at, Unset):
            verification_checked_at = self.verification_checked_at.isoformat()

        automatic_previews = self.automatic_previews

        repository_previews = self.repository_previews

        next_actions: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.next_actions, Unset):
            next_actions = []
            for next_actions_item_data in self.next_actions:
                next_actions_item = next_actions_item_data.to_dict()
                next_actions.append(next_actions_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "commit_sha": commit_sha,
                "source_root": source_root,
                "framework": framework,
                "start_command": start_command,
                "check_path": check_path,
                "app": app,
                "preview_app": preview_app,
                "visibility": visibility,
                "verified": verified,
            }
        )
        if operation_id is not UNSET:
            field_dict["operation_id"] = operation_id
        if pull_request is not UNSET:
            field_dict["pull_request"] = pull_request
        if repository_url is not UNSET:
            field_dict["repository_url"] = repository_url
        if production is not UNSET:
            field_dict["production"] = production
        if activation is not UNSET:
            field_dict["activation"] = activation
        if quota is not UNSET:
            field_dict["quota"] = quota
        if current_head_sha is not UNSET:
            field_dict["current_head_sha"] = current_head_sha
        if head_status is not UNSET:
            field_dict["head_status"] = head_status
        if base_branch is not UNSET:
            field_dict["base_branch"] = base_branch
        if preview_app_limit is not UNSET:
            field_dict["preview_app_limit"] = preview_app_limit
        if start_command_pinned is not UNSET:
            field_dict["start_command_pinned"] = start_command_pinned
        if preview_url is not UNSET:
            field_dict["preview_url"] = preview_url
        if review_url is not UNSET:
            field_dict["review_url"] = review_url
        if missing_keys is not UNSET:
            field_dict["missing_keys"] = missing_keys
        if secret_entry is not UNSET:
            field_dict["secret_entry"] = secret_entry
        if review_expires_at is not UNSET:
            field_dict["review_expires_at"] = review_expires_at
        if deployment_id is not UNSET:
            field_dict["deployment_id"] = deployment_id
        if deployment_status is not UNSET:
            field_dict["deployment_status"] = deployment_status
        if verification is not UNSET:
            field_dict["verification"] = verification
        if proof is not UNSET:
            field_dict["proof"] = proof
        if verification_checked_at is not UNSET:
            field_dict["verification_checked_at"] = verification_checked_at
        if automatic_previews is not UNSET:
            field_dict["automatic_previews"] = automatic_previews
        if repository_previews is not UNSET:
            field_dict["repository_previews"] = repository_previews
        if next_actions is not UNSET:
            field_dict["next_actions"] = next_actions

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.deployment_response_check_result import DeploymentResponseCheckResult
        from ..models.first_git_next_action import FirstGitNextAction
        from ..models.first_git_preview_quota import FirstGitPreviewQuota
        from ..models.first_git_preview_secret_entry import FirstGitPreviewSecretEntry
        from ..models.first_git_production_activation import FirstGitProductionActivation
        from ..models.first_git_production_stage import FirstGitProductionStage
        from ..models.preview_verification_response import PreviewVerificationResponse

        d = dict(src_dict)
        status = d.pop("status")

        commit_sha = d.pop("commit_sha")

        source_root = d.pop("source_root")

        framework = d.pop("framework")

        start_command = d.pop("start_command")

        check_path = d.pop("check_path")

        app = d.pop("app")

        preview_app = d.pop("preview_app")

        visibility = check_first_git_preview_visibility(d.pop("visibility"))

        verified = d.pop("verified")

        operation_id = d.pop("operation_id", UNSET)

        pull_request = d.pop("pull_request", UNSET)

        repository_url = d.pop("repository_url", UNSET)

        _production = d.pop("production", UNSET)
        production: FirstGitProductionStage | Unset
        if isinstance(_production, Unset):
            production = UNSET
        else:
            production = FirstGitProductionStage.from_dict(_production)

        _activation = d.pop("activation", UNSET)
        activation: FirstGitProductionActivation | Unset
        if isinstance(_activation, Unset):
            activation = UNSET
        else:
            activation = FirstGitProductionActivation.from_dict(_activation)

        _quota = d.pop("quota", UNSET)
        quota: FirstGitPreviewQuota | Unset
        if isinstance(_quota, Unset):
            quota = UNSET
        else:
            quota = FirstGitPreviewQuota.from_dict(_quota)

        current_head_sha = d.pop("current_head_sha", UNSET)

        head_status = d.pop("head_status", UNSET)

        base_branch = d.pop("base_branch", UNSET)

        preview_app_limit = d.pop("preview_app_limit", UNSET)

        start_command_pinned = d.pop("start_command_pinned", UNSET)

        preview_url = d.pop("preview_url", UNSET)

        review_url = d.pop("review_url", UNSET)

        missing_keys = cast(list[str], d.pop("missing_keys", UNSET))

        _secret_entry = d.pop("secret_entry", UNSET)
        secret_entry: FirstGitPreviewSecretEntry | Unset
        if isinstance(_secret_entry, Unset):
            secret_entry = UNSET
        else:
            secret_entry = FirstGitPreviewSecretEntry.from_dict(_secret_entry)

        _review_expires_at = d.pop("review_expires_at", UNSET)
        review_expires_at: datetime.datetime | Unset
        if isinstance(_review_expires_at, Unset):
            review_expires_at = UNSET
        else:
            review_expires_at = datetime.datetime.fromisoformat(_review_expires_at)

        deployment_id = d.pop("deployment_id", UNSET)

        deployment_status = d.pop("deployment_status", UNSET)

        _verification = d.pop("verification", UNSET)
        verification: DeploymentResponseCheckResult | Unset
        if isinstance(_verification, Unset):
            verification = UNSET
        else:
            verification = DeploymentResponseCheckResult.from_dict(_verification)

        _proof = d.pop("proof", UNSET)
        proof: PreviewVerificationResponse | Unset
        if isinstance(_proof, Unset):
            proof = UNSET
        else:
            proof = PreviewVerificationResponse.from_dict(_proof)

        _verification_checked_at = d.pop("verification_checked_at", UNSET)
        verification_checked_at: datetime.datetime | Unset
        if isinstance(_verification_checked_at, Unset):
            verification_checked_at = UNSET
        else:
            verification_checked_at = datetime.datetime.fromisoformat(_verification_checked_at)

        automatic_previews = d.pop("automatic_previews", UNSET)

        repository_previews = d.pop("repository_previews", UNSET)

        _next_actions = d.pop("next_actions", UNSET)
        next_actions: list[FirstGitNextAction] | Unset = UNSET
        if _next_actions is not UNSET:
            next_actions = []
            for next_actions_item_data in _next_actions:
                next_actions_item = FirstGitNextAction.from_dict(next_actions_item_data)

                next_actions.append(next_actions_item)

        first_git_preview = cls(
            status=status,
            commit_sha=commit_sha,
            source_root=source_root,
            framework=framework,
            start_command=start_command,
            check_path=check_path,
            app=app,
            preview_app=preview_app,
            visibility=visibility,
            verified=verified,
            operation_id=operation_id,
            pull_request=pull_request,
            repository_url=repository_url,
            production=production,
            activation=activation,
            quota=quota,
            current_head_sha=current_head_sha,
            head_status=head_status,
            base_branch=base_branch,
            preview_app_limit=preview_app_limit,
            start_command_pinned=start_command_pinned,
            preview_url=preview_url,
            review_url=review_url,
            missing_keys=missing_keys,
            secret_entry=secret_entry,
            review_expires_at=review_expires_at,
            deployment_id=deployment_id,
            deployment_status=deployment_status,
            verification=verification,
            proof=proof,
            verification_checked_at=verification_checked_at,
            automatic_previews=automatic_previews,
            repository_previews=repository_previews,
            next_actions=next_actions,
        )

        first_git_preview.additional_properties = d
        return first_git_preview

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
