from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define

from ..models.git_hub_deployment_policy_patch_preview_mode import (
    GitHubDeploymentPolicyPatchPreviewMode,
    check_git_hub_deployment_policy_patch_preview_mode,
)
from ..models.git_hub_deployment_policy_patch_preview_service_policy import (
    GitHubDeploymentPolicyPatchPreviewServicePolicy,
    check_git_hub_deployment_policy_patch_preview_service_policy,
)
from ..models.git_hub_deployment_policy_patch_production_trigger import (
    GitHubDeploymentPolicyPatchProductionTrigger,
    check_git_hub_deployment_policy_patch_production_trigger,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.git_hub_ci_gate import GitHubCIGate
    from ..models.preview_browser_requirement import PreviewBrowserRequirement


T = TypeVar("T", bound="GitHubDeploymentPolicyPatch")


@_attrs_define
class GitHubDeploymentPolicyPatch:
    """Partial replacement for a project's GitHub deployment policy."""

    native_preview_required: bool | Unset = UNSET
    """ Require an exact native response receipt for this app's GitHub preview check. """
    ci_gate: GitHubCIGate | Unset = UNSET
    """ The upstream CI workflow file and the deploy workflow file for GitHub CI-gated releases. """
    root_dir: str | Unset = UNSET
    ignored_paths: list[str] | Unset = UNSET
    preview_enabled: bool | Unset = UNSET
    preview_ttl_hours: int | Unset = UNSET
    preview_bot_prs: bool | Unset = UNSET
    preview_draft_prs: bool | Unset = UNSET
    preview_service_policy: GitHubDeploymentPolicyPatchPreviewServicePolicy | Unset = UNSET
    production_trigger: GitHubDeploymentPolicyPatchProductionTrigger | Unset = UNSET
    preview_browser_spec: str | Unset = UNSET
    """ New or changed Playwright spec to prepare in advisory mode. An empty value clears the check. """
    preview_browser_workflow: str | Unset = UNSET
    """ YAML workflow path directly under .github/workflows. Defaults to .github/workflows/gregale.yml for a new
    check. """
    require_preview_browser: PreviewBrowserRequirement | Unset = UNSET
    """ Current passing browser check to require for the project. Provide this field on its own in the policy patch.
    """
    preview_mode: GitHubDeploymentPolicyPatchPreviewMode | Unset = UNSET

    def to_dict(self) -> dict[str, Any]:
        native_preview_required = self.native_preview_required

        ci_gate: dict[str, Any] | Unset = UNSET
        if not isinstance(self.ci_gate, Unset):
            ci_gate = self.ci_gate.to_dict()

        root_dir = self.root_dir

        ignored_paths: list[str] | Unset = UNSET
        if not isinstance(self.ignored_paths, Unset):
            ignored_paths = self.ignored_paths

        preview_enabled = self.preview_enabled

        preview_ttl_hours = self.preview_ttl_hours

        preview_bot_prs = self.preview_bot_prs

        preview_draft_prs = self.preview_draft_prs

        preview_service_policy: str | Unset = UNSET
        if not isinstance(self.preview_service_policy, Unset):
            preview_service_policy = self.preview_service_policy

        production_trigger: str | Unset = UNSET
        if not isinstance(self.production_trigger, Unset):
            production_trigger = self.production_trigger

        preview_browser_spec = self.preview_browser_spec

        preview_browser_workflow = self.preview_browser_workflow

        require_preview_browser: dict[str, Any] | Unset = UNSET
        if not isinstance(self.require_preview_browser, Unset):
            require_preview_browser = self.require_preview_browser.to_dict()

        preview_mode: str | Unset = UNSET
        if not isinstance(self.preview_mode, Unset):
            preview_mode = self.preview_mode

        field_dict: dict[str, Any] = {}

        field_dict.update({})
        if native_preview_required is not UNSET:
            field_dict["native_preview_required"] = native_preview_required
        if ci_gate is not UNSET:
            field_dict["ci_gate"] = ci_gate
        if root_dir is not UNSET:
            field_dict["root_dir"] = root_dir
        if ignored_paths is not UNSET:
            field_dict["ignored_paths"] = ignored_paths
        if preview_enabled is not UNSET:
            field_dict["preview_enabled"] = preview_enabled
        if preview_ttl_hours is not UNSET:
            field_dict["preview_ttl_hours"] = preview_ttl_hours
        if preview_bot_prs is not UNSET:
            field_dict["preview_bot_prs"] = preview_bot_prs
        if preview_draft_prs is not UNSET:
            field_dict["preview_draft_prs"] = preview_draft_prs
        if preview_service_policy is not UNSET:
            field_dict["preview_service_policy"] = preview_service_policy
        if production_trigger is not UNSET:
            field_dict["production_trigger"] = production_trigger
        if preview_browser_spec is not UNSET:
            field_dict["preview_browser_spec"] = preview_browser_spec
        if preview_browser_workflow is not UNSET:
            field_dict["preview_browser_workflow"] = preview_browser_workflow
        if require_preview_browser is not UNSET:
            field_dict["require_preview_browser"] = require_preview_browser
        if preview_mode is not UNSET:
            field_dict["preview_mode"] = preview_mode

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.git_hub_ci_gate import GitHubCIGate
        from ..models.preview_browser_requirement import PreviewBrowserRequirement

        d = dict(src_dict)
        native_preview_required = d.pop("native_preview_required", UNSET)

        _ci_gate = d.pop("ci_gate", UNSET)
        ci_gate: GitHubCIGate | Unset
        if isinstance(_ci_gate, Unset):
            ci_gate = UNSET
        else:
            ci_gate = GitHubCIGate.from_dict(_ci_gate)

        root_dir = d.pop("root_dir", UNSET)

        ignored_paths = cast(list[str], d.pop("ignored_paths", UNSET))

        preview_enabled = d.pop("preview_enabled", UNSET)

        preview_ttl_hours = d.pop("preview_ttl_hours", UNSET)

        preview_bot_prs = d.pop("preview_bot_prs", UNSET)

        preview_draft_prs = d.pop("preview_draft_prs", UNSET)

        _preview_service_policy = d.pop("preview_service_policy", UNSET)
        preview_service_policy: GitHubDeploymentPolicyPatchPreviewServicePolicy | Unset
        if isinstance(_preview_service_policy, Unset):
            preview_service_policy = UNSET
        else:
            preview_service_policy = check_git_hub_deployment_policy_patch_preview_service_policy(
                _preview_service_policy
            )

        _production_trigger = d.pop("production_trigger", UNSET)
        production_trigger: GitHubDeploymentPolicyPatchProductionTrigger | Unset
        if isinstance(_production_trigger, Unset):
            production_trigger = UNSET
        else:
            production_trigger = check_git_hub_deployment_policy_patch_production_trigger(_production_trigger)

        preview_browser_spec = d.pop("preview_browser_spec", UNSET)

        preview_browser_workflow = d.pop("preview_browser_workflow", UNSET)

        _require_preview_browser = d.pop("require_preview_browser", UNSET)
        require_preview_browser: PreviewBrowserRequirement | Unset
        if isinstance(_require_preview_browser, Unset):
            require_preview_browser = UNSET
        else:
            require_preview_browser = PreviewBrowserRequirement.from_dict(_require_preview_browser)

        _preview_mode = d.pop("preview_mode", UNSET)
        preview_mode: GitHubDeploymentPolicyPatchPreviewMode | Unset
        if isinstance(_preview_mode, Unset):
            preview_mode = UNSET
        else:
            preview_mode = check_git_hub_deployment_policy_patch_preview_mode(_preview_mode)

        git_hub_deployment_policy_patch = cls(
            native_preview_required=native_preview_required,
            ci_gate=ci_gate,
            root_dir=root_dir,
            ignored_paths=ignored_paths,
            preview_enabled=preview_enabled,
            preview_ttl_hours=preview_ttl_hours,
            preview_bot_prs=preview_bot_prs,
            preview_draft_prs=preview_draft_prs,
            preview_service_policy=preview_service_policy,
            production_trigger=production_trigger,
            preview_browser_spec=preview_browser_spec,
            preview_browser_workflow=preview_browser_workflow,
            require_preview_browser=require_preview_browser,
            preview_mode=preview_mode,
        )

        return git_hub_deployment_policy_patch
