from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.git_hub_push_actions_run import GitHubPushActionsRun
    from ..models.git_hub_push_production import GitHubPushProduction
    from ..models.git_hub_push_release_check import GitHubPushReleaseCheck
    from ..models.promotion_serving_verification import PromotionServingVerification


T = TypeVar("T", bound="GitHubPushRelease")


@_attrs_define
class GitHubPushRelease:
    """The release and Actions evidence associated with one exact GitHub push."""

    app: str
    app_id: UUID
    repository: str
    commit_sha: str
    branch: str
    status: str
    terminal: bool
    """Whether this snapshot ends the push watch."""
    message: str
    delivery_status: str | Unset = UNSET
    skip_reason: str | Unset = UNSET
    deployment_id: UUID | Unset = UNSET
    deployment_status: str | Unset = UNSET
    build_id: UUID | Unset = UNSET
    build_status: str | Unset = UNSET
    deployment_ids: list[UUID] | Unset = UNSET
    """Exact native deployments when the commit and branch have multiple matches."""
    http_check: GitHubPushReleaseCheck | Unset = UNSET
    """A recorded HTTP check for the deployment associated with a push."""
    current_production: GitHubPushProduction | Unset = UNSET
    """The exact deployment assigned 100 percent of production traffic."""
    production_check_available: bool | Unset = UNSET
    """Whether the selected release can be verified on the canonical public URL."""
    production_proof: PromotionServingVerification | Unset = UNSET
    """The observed production response and its serving deployment after promotion."""
    actions_run: GitHubPushActionsRun | Unset = UNSET
    """Details of the GitHub Actions run tied to the selected push."""
    ci_run: GitHubPushActionsRun | Unset = UNSET
    """Details of the GitHub Actions run tied to the selected push."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app = self.app

        app_id = str(self.app_id)

        repository = self.repository

        commit_sha = self.commit_sha

        branch = self.branch

        status = self.status

        terminal = self.terminal

        message = self.message

        delivery_status = self.delivery_status

        skip_reason = self.skip_reason

        deployment_id: str | Unset = UNSET
        if not isinstance(self.deployment_id, Unset):
            deployment_id = str(self.deployment_id)

        deployment_status = self.deployment_status

        build_id: str | Unset = UNSET
        if not isinstance(self.build_id, Unset):
            build_id = str(self.build_id)

        build_status = self.build_status

        deployment_ids: list[str] | Unset = UNSET
        if not isinstance(self.deployment_ids, Unset):
            deployment_ids = []
            for deployment_ids_item_data in self.deployment_ids:
                deployment_ids_item = str(deployment_ids_item_data)
                deployment_ids.append(deployment_ids_item)

        http_check: dict[str, Any] | Unset = UNSET
        if not isinstance(self.http_check, Unset):
            http_check = self.http_check.to_dict()

        current_production: dict[str, Any] | Unset = UNSET
        if not isinstance(self.current_production, Unset):
            current_production = self.current_production.to_dict()

        production_check_available = self.production_check_available

        production_proof: dict[str, Any] | Unset = UNSET
        if not isinstance(self.production_proof, Unset):
            production_proof = self.production_proof.to_dict()

        actions_run: dict[str, Any] | Unset = UNSET
        if not isinstance(self.actions_run, Unset):
            actions_run = self.actions_run.to_dict()

        ci_run: dict[str, Any] | Unset = UNSET
        if not isinstance(self.ci_run, Unset):
            ci_run = self.ci_run.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app": app,
                "app_id": app_id,
                "repository": repository,
                "commit_sha": commit_sha,
                "branch": branch,
                "status": status,
                "terminal": terminal,
                "message": message,
            }
        )
        if delivery_status is not UNSET:
            field_dict["delivery_status"] = delivery_status
        if skip_reason is not UNSET:
            field_dict["skip_reason"] = skip_reason
        if deployment_id is not UNSET:
            field_dict["deployment_id"] = deployment_id
        if deployment_status is not UNSET:
            field_dict["deployment_status"] = deployment_status
        if build_id is not UNSET:
            field_dict["build_id"] = build_id
        if build_status is not UNSET:
            field_dict["build_status"] = build_status
        if deployment_ids is not UNSET:
            field_dict["deployment_ids"] = deployment_ids
        if http_check is not UNSET:
            field_dict["http_check"] = http_check
        if current_production is not UNSET:
            field_dict["current_production"] = current_production
        if production_check_available is not UNSET:
            field_dict["production_check_available"] = production_check_available
        if production_proof is not UNSET:
            field_dict["production_proof"] = production_proof
        if actions_run is not UNSET:
            field_dict["actions_run"] = actions_run
        if ci_run is not UNSET:
            field_dict["ci_run"] = ci_run

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.git_hub_push_actions_run import GitHubPushActionsRun
        from ..models.git_hub_push_production import GitHubPushProduction
        from ..models.git_hub_push_release_check import GitHubPushReleaseCheck
        from ..models.promotion_serving_verification import PromotionServingVerification

        d = dict(src_dict)
        app = d.pop("app")

        app_id = UUID(d.pop("app_id"))

        repository = d.pop("repository")

        commit_sha = d.pop("commit_sha")

        branch = d.pop("branch")

        status = d.pop("status")

        terminal = d.pop("terminal")

        message = d.pop("message")

        delivery_status = d.pop("delivery_status", UNSET)

        skip_reason = d.pop("skip_reason", UNSET)

        _deployment_id = d.pop("deployment_id", UNSET)
        deployment_id: UUID | Unset
        if isinstance(_deployment_id, Unset):
            deployment_id = UNSET
        else:
            deployment_id = UUID(_deployment_id)

        deployment_status = d.pop("deployment_status", UNSET)

        _build_id = d.pop("build_id", UNSET)
        build_id: UUID | Unset
        if isinstance(_build_id, Unset):
            build_id = UNSET
        else:
            build_id = UUID(_build_id)

        build_status = d.pop("build_status", UNSET)

        _deployment_ids = d.pop("deployment_ids", UNSET)
        deployment_ids: list[UUID] | Unset = UNSET
        if _deployment_ids is not UNSET:
            deployment_ids = []
            for deployment_ids_item_data in _deployment_ids:
                deployment_ids_item = UUID(deployment_ids_item_data)

                deployment_ids.append(deployment_ids_item)

        _http_check = d.pop("http_check", UNSET)
        http_check: GitHubPushReleaseCheck | Unset
        if isinstance(_http_check, Unset):
            http_check = UNSET
        else:
            http_check = GitHubPushReleaseCheck.from_dict(_http_check)

        _current_production = d.pop("current_production", UNSET)
        current_production: GitHubPushProduction | Unset
        if isinstance(_current_production, Unset):
            current_production = UNSET
        else:
            current_production = GitHubPushProduction.from_dict(_current_production)

        production_check_available = d.pop("production_check_available", UNSET)

        _production_proof = d.pop("production_proof", UNSET)
        production_proof: PromotionServingVerification | Unset
        if isinstance(_production_proof, Unset):
            production_proof = UNSET
        else:
            production_proof = PromotionServingVerification.from_dict(_production_proof)

        _actions_run = d.pop("actions_run", UNSET)
        actions_run: GitHubPushActionsRun | Unset
        if isinstance(_actions_run, Unset):
            actions_run = UNSET
        else:
            actions_run = GitHubPushActionsRun.from_dict(_actions_run)

        _ci_run = d.pop("ci_run", UNSET)
        ci_run: GitHubPushActionsRun | Unset
        if isinstance(_ci_run, Unset):
            ci_run = UNSET
        else:
            ci_run = GitHubPushActionsRun.from_dict(_ci_run)

        git_hub_push_release = cls(
            app=app,
            app_id=app_id,
            repository=repository,
            commit_sha=commit_sha,
            branch=branch,
            status=status,
            terminal=terminal,
            message=message,
            delivery_status=delivery_status,
            skip_reason=skip_reason,
            deployment_id=deployment_id,
            deployment_status=deployment_status,
            build_id=build_id,
            build_status=build_status,
            deployment_ids=deployment_ids,
            http_check=http_check,
            current_production=current_production,
            production_check_available=production_check_available,
            production_proof=production_proof,
            actions_run=actions_run,
            ci_run=ci_run,
        )

        git_hub_push_release.additional_properties = d
        return git_hub_push_release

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
