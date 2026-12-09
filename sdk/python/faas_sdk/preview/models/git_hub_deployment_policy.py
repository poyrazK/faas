from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.git_hub_deployment_policy_preview_mode import (
    GitHubDeploymentPolicyPreviewMode,
    check_git_hub_deployment_policy_preview_mode,
)
from ..models.git_hub_deployment_policy_preview_service_policy import (
    GitHubDeploymentPolicyPreviewServicePolicy,
    check_git_hub_deployment_policy_preview_service_policy,
)
from ..models.git_hub_deployment_policy_production_trigger import (
    GitHubDeploymentPolicyProductionTrigger,
    check_git_hub_deployment_policy_production_trigger,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.git_hub_ci_gate import GitHubCIGate


T = TypeVar("T", bound="GitHubDeploymentPolicy")


@_attrs_define
class GitHubDeploymentPolicy:
    """Customer-owned project-level GitHub deployment behaviour."""

    project_id: UUID
    root_dir: str
    """ Repository-relative root used when the project has a root workload. """
    ignored_paths: list[str]
    """ Exact paths, one-segment globs, or trailing /** directory patterns that do not trigger builds. """
    preview_enabled: bool = True
    preview_ttl_hours: int = 168
    preview_service_policy: GitHubDeploymentPolicyPreviewServicePolicy = "deny"
    """ Controls calls from project previews to production internal
    services. `deny` rejects the call before discovery or wake-up;
    `allow_marked` permits it and marks the request as preview-origin
    traffic. Legacy projects are migrated to `deny`; `allow_marked`
    requires an explicit policy update.
     """
    production_trigger: GitHubDeploymentPolicyProductionTrigger = "webhook"
    """ The single production deploy authority; GitHub App PR previews continue in either mode. """
    native_preview_required: bool | Unset = UNSET
    """ Require an exact native response receipt for this app's GitHub preview check. """
    ci_gate: GitHubCIGate | Unset = UNSET
    """ The upstream CI workflow file and the deploy workflow file for GitHub CI-gated releases. """
    workload_root_dir: str | Unset = UNSET
    """ Repository-relative directory of this app's workload. An explicit workload directory takes precedence over
    the project root. """
    preview_bot_prs: bool | Unset = False
    """ Preview pull requests opened by bots such as Dependabot and Renovate. Off by default so they do not use up
    the preview allowance. """
    preview_draft_prs: bool | Unset = True
    """ Preview draft pull requests. When off, a draft gets its preview once it is marked ready for review. """
    preview_browser_spec: str | Unset = UNSET
    """ Repository-relative Playwright spec configured for app-mode PR previews. """
    preview_browser_advisory: bool | Unset = UNSET
    """ The browser check is in setup and preview readiness is independent of its result. """
    preview_browser_workflow: str | Unset = UNSET
    """ Repository-relative GitHub Actions workflow for the browser check. """
    preview_mode: GitHubDeploymentPolicyPreviewMode | Unset = "app"
    """ How pull requests are previewed. `app` gives each previewed
    workload its own preview app. `branch` makes environment branch
    `pr-{N}` of production for each pull request and deploys the PR
    head into it. Choosing `branch` needs the
    platform to enable branch previews.
     """
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        project_id = str(self.project_id)

        root_dir = self.root_dir

        ignored_paths = self.ignored_paths

        preview_enabled = self.preview_enabled

        preview_ttl_hours = self.preview_ttl_hours

        preview_service_policy: str = self.preview_service_policy

        production_trigger: str = self.production_trigger

        native_preview_required = self.native_preview_required

        ci_gate: dict[str, Any] | Unset = UNSET
        if not isinstance(self.ci_gate, Unset):
            ci_gate = self.ci_gate.to_dict()

        workload_root_dir = self.workload_root_dir

        preview_bot_prs = self.preview_bot_prs

        preview_draft_prs = self.preview_draft_prs

        preview_browser_spec = self.preview_browser_spec

        preview_browser_advisory = self.preview_browser_advisory

        preview_browser_workflow = self.preview_browser_workflow

        preview_mode: str | Unset = UNSET
        if not isinstance(self.preview_mode, Unset):
            preview_mode = self.preview_mode

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "project_id": project_id,
                "root_dir": root_dir,
                "ignored_paths": ignored_paths,
                "preview_enabled": preview_enabled,
                "preview_ttl_hours": preview_ttl_hours,
                "preview_service_policy": preview_service_policy,
                "production_trigger": production_trigger,
            }
        )
        if native_preview_required is not UNSET:
            field_dict["native_preview_required"] = native_preview_required
        if ci_gate is not UNSET:
            field_dict["ci_gate"] = ci_gate
        if workload_root_dir is not UNSET:
            field_dict["workload_root_dir"] = workload_root_dir
        if preview_bot_prs is not UNSET:
            field_dict["preview_bot_prs"] = preview_bot_prs
        if preview_draft_prs is not UNSET:
            field_dict["preview_draft_prs"] = preview_draft_prs
        if preview_browser_spec is not UNSET:
            field_dict["preview_browser_spec"] = preview_browser_spec
        if preview_browser_advisory is not UNSET:
            field_dict["preview_browser_advisory"] = preview_browser_advisory
        if preview_browser_workflow is not UNSET:
            field_dict["preview_browser_workflow"] = preview_browser_workflow
        if preview_mode is not UNSET:
            field_dict["preview_mode"] = preview_mode

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.git_hub_ci_gate import GitHubCIGate

        d = dict(src_dict)
        project_id = UUID(d.pop("project_id"))

        root_dir = d.pop("root_dir")

        ignored_paths = cast(list[str], d.pop("ignored_paths"))

        preview_enabled = d.pop("preview_enabled")

        preview_ttl_hours = d.pop("preview_ttl_hours")

        preview_service_policy = check_git_hub_deployment_policy_preview_service_policy(d.pop("preview_service_policy"))

        production_trigger = check_git_hub_deployment_policy_production_trigger(d.pop("production_trigger"))

        native_preview_required = d.pop("native_preview_required", UNSET)

        _ci_gate = d.pop("ci_gate", UNSET)
        ci_gate: GitHubCIGate | Unset
        if isinstance(_ci_gate, Unset):
            ci_gate = UNSET
        else:
            ci_gate = GitHubCIGate.from_dict(_ci_gate)

        workload_root_dir = d.pop("workload_root_dir", UNSET)

        preview_bot_prs = d.pop("preview_bot_prs", UNSET)

        preview_draft_prs = d.pop("preview_draft_prs", UNSET)

        preview_browser_spec = d.pop("preview_browser_spec", UNSET)

        preview_browser_advisory = d.pop("preview_browser_advisory", UNSET)

        preview_browser_workflow = d.pop("preview_browser_workflow", UNSET)

        _preview_mode = d.pop("preview_mode", UNSET)
        preview_mode: GitHubDeploymentPolicyPreviewMode | Unset
        if isinstance(_preview_mode, Unset):
            preview_mode = UNSET
        else:
            preview_mode = check_git_hub_deployment_policy_preview_mode(_preview_mode)

        git_hub_deployment_policy = cls(
            project_id=project_id,
            root_dir=root_dir,
            ignored_paths=ignored_paths,
            preview_enabled=preview_enabled,
            preview_ttl_hours=preview_ttl_hours,
            preview_service_policy=preview_service_policy,
            production_trigger=production_trigger,
            native_preview_required=native_preview_required,
            ci_gate=ci_gate,
            workload_root_dir=workload_root_dir,
            preview_bot_prs=preview_bot_prs,
            preview_draft_prs=preview_draft_prs,
            preview_browser_spec=preview_browser_spec,
            preview_browser_advisory=preview_browser_advisory,
            preview_browser_workflow=preview_browser_workflow,
            preview_mode=preview_mode,
        )

        git_hub_deployment_policy.additional_properties = d
        return git_hub_deployment_policy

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
