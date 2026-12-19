from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.deployment_stage_state_current import DeploymentStageStateCurrent, check_deployment_stage_state_current
from ..models.deployment_stage_state_retry_requested_stage import (
    DeploymentStageStateRetryRequestedStage,
    check_deployment_stage_state_retry_requested_stage,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.deployment_build_dependency_gate import DeploymentBuildDependencyGate
    from ..models.deployment_dependency_gate import DeploymentDependencyGate
    from ..models.deployment_hosting_verification import DeploymentHostingVerification
    from ..models.deployment_retry_intent import DeploymentRetryIntent
    from ..models.deployment_stage_history_entry import DeploymentStageHistoryEntry
    from ..models.deployment_stage_state_first_git_production_activation import (
        DeploymentStageStateFirstGitProductionActivation,
    )
    from ..models.deployment_stage_state_preview_fix_publication import DeploymentStageStatePreviewFixPublication
    from ..models.deployment_stage_state_preview_route_publications import DeploymentStageStatePreviewRoutePublications
    from ..models.deployment_stage_state_preview_verifications_by_head import (
        DeploymentStageStatePreviewVerificationsByHead,
    )
    from ..models.deployment_stage_state_rebuild import DeploymentStageStateRebuild
    from ..models.deployment_stage_state_staged_github_check import DeploymentStageStateStagedGithubCheck
    from ..models.deployment_stage_state_staged_preview_route_checks import DeploymentStageStateStagedPreviewRouteChecks
    from ..models.first_git_production_tracking import FirstGitProductionTracking
    from ..models.preview_browser_check import PreviewBrowserCheck
    from ..models.preview_verification_response import PreviewVerificationResponse


T = TypeVar("T", bound="DeploymentStageState")


@_attrs_define
class DeploymentStageState:
    """Customer-visible deployment stage progress. `current` is the open stage, or an empty string once the deployment is
    live, failed or cancelled and that stage has moved into `history`.

    """

    current: DeploymentStageStateCurrent
    history: list[DeploymentStageHistoryEntry]
    """Closed stages, oldest first. Writers keep the most recent 64 (MaxStageHistory)."""
    current_started_at: datetime.datetime | None | Unset = UNSET
    """Start of the open stage. Null or absent when no stage is open, and on legacy rows created before stage
    timing."""
    retry_requested_stage: DeploymentStageStateRetryRequestedStage | Unset = UNSET
    """Stage a retry asked to resume from. Present only on retry deployments, which always restart at
    source_download."""
    retry_restart_reason: str | Unset = UNSET
    """Why a retry restarted from source_download rather than retry_requested_stage."""
    retry_intent: DeploymentRetryIntent | Unset = UNSET
    """Admission-time release intent retained across routing, failure and stage changes. Absent on legacy
    deployments."""
    dependency_gate: DeploymentDependencyGate | Unset = UNSET
    """Compose dependency readiness gate pinned at admission. The deadline starts when the candidate first presents
    its own readiness proof."""
    build_dependency_gate: DeploymentBuildDependencyGate | Unset = UNSET
    """Build-time wait on the API deployments a guided service migration selected. It is checked before cache
    lookup and slot allocation and never holds a build slot while waiting."""
    hosting_verification: DeploymentHostingVerification | Unset = UNSET
    """Candidate hosting verification recovery progress. last_error_code distinguishes publication, gateway,
    transport and candidate-evidence failures; a transport failure does not attribute blame to the app or platform.
    retry_not_before is an eligibility floor, not a promised delivery time; completed_at means the attempt finished,
    while the hosting receipt records its verdict."""
    preview_response_contract_sha256: str | Unset = UNSET
    """Digest of the verification contract selected for a PR preview."""
    first_git_production_preview_id: UUID | Unset = UNSET
    """Private repository preview that supplied this staged production build."""
    first_git_production_proof: PreviewVerificationResponse | Unset = UNSET
    """The response check recorded against a specific preview deployment and commit."""
    first_git_production_resume_until: datetime.datetime | Unset = UNSET
    """Deadline for resuming an accepted first production stage whose build has not queued."""
    first_git_production_tracking: FirstGitProductionTracking | Unset = UNSET
    """The saved production tracking review, repository binding, or exact push and response evidence."""
    first_git_production_activation: DeploymentStageStateFirstGitProductionActivation | Unset = UNSET
    """Saved state of the exact first release activation and its public response check."""
    rebuild: DeploymentStageStateRebuild | Unset = UNSET
    """Exact deployment and cache mode selected when this rebuild was accepted."""
    preview_verification: PreviewVerificationResponse | Unset = UNSET
    """The response check recorded against a specific preview deployment and commit."""
    preview_verifications_by_head: DeploymentStageStatePreviewVerificationsByHead | Unset = UNSET
    """Response verification receipts for pull request heads that reused this deployment."""
    preview_fix_failed_deployment_id: str | Unset = UNSET
    """Failed preview deployment associated with this fix."""
    preview_fix_publication: DeploymentStageStatePreviewFixPublication | Unset = UNSET
    """Publication attempt and status of the preview fix comparison."""
    preview_route_publications: DeploymentStageStatePreviewRoutePublications | Unset = UNSET
    """Publication records keyed by the captured request pair."""
    preview_route_check_generation: int | Unset = UNSET
    """Revision of the set of preview route publication records."""
    staged_preview_route_checks: DeploymentStageStateStagedPreviewRouteChecks | Unset = UNSET
    """Recorded route checks keyed by the captured request pair."""
    staged_predecessor_deployment_id: str | Unset = UNSET
    """Deployment serving before this production candidate staged."""
    staged_response_path: str | Unset = UNSET
    """Application response path required for this staged production candidate."""
    staged_verification_workflow: bool | Unset = UNSET
    """Whether the staged release uses the recorded verification workflow."""
    staged_check_policy_revision: int | Unset = UNSET
    """Check-policy revision captured for the staged release."""
    staged_github_check: DeploymentStageStateStagedGithubCheck | Unset = UNSET
    """GitHub Actions requirement captured for this staged release."""
    staged_browser_check_spec: str | Unset = UNSET
    """Repository-relative Playwright spec required before this candidate receives traffic."""
    staged_browser_check: PreviewBrowserCheck | Unset = UNSET
    """Browser verification tied to the selected release or PR workload set and GitHub Actions run."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        current: str = self.current

        history = []
        for history_item_data in self.history:
            history_item = history_item_data.to_dict()
            history.append(history_item)

        current_started_at: None | str | Unset
        if isinstance(self.current_started_at, Unset):
            current_started_at = UNSET
        elif isinstance(self.current_started_at, datetime.datetime):
            current_started_at = self.current_started_at.isoformat()
        else:
            current_started_at = self.current_started_at

        retry_requested_stage: str | Unset = UNSET
        if not isinstance(self.retry_requested_stage, Unset):
            retry_requested_stage = self.retry_requested_stage

        retry_restart_reason = self.retry_restart_reason

        retry_intent: dict[str, Any] | Unset = UNSET
        if not isinstance(self.retry_intent, Unset):
            retry_intent = self.retry_intent.to_dict()

        dependency_gate: dict[str, Any] | Unset = UNSET
        if not isinstance(self.dependency_gate, Unset):
            dependency_gate = self.dependency_gate.to_dict()

        build_dependency_gate: dict[str, Any] | Unset = UNSET
        if not isinstance(self.build_dependency_gate, Unset):
            build_dependency_gate = self.build_dependency_gate.to_dict()

        hosting_verification: dict[str, Any] | Unset = UNSET
        if not isinstance(self.hosting_verification, Unset):
            hosting_verification = self.hosting_verification.to_dict()

        preview_response_contract_sha256 = self.preview_response_contract_sha256

        first_git_production_preview_id: str | Unset = UNSET
        if not isinstance(self.first_git_production_preview_id, Unset):
            first_git_production_preview_id = str(self.first_git_production_preview_id)

        first_git_production_proof: dict[str, Any] | Unset = UNSET
        if not isinstance(self.first_git_production_proof, Unset):
            first_git_production_proof = self.first_git_production_proof.to_dict()

        first_git_production_resume_until: str | Unset = UNSET
        if not isinstance(self.first_git_production_resume_until, Unset):
            first_git_production_resume_until = self.first_git_production_resume_until.isoformat()

        first_git_production_tracking: dict[str, Any] | Unset = UNSET
        if not isinstance(self.first_git_production_tracking, Unset):
            first_git_production_tracking = self.first_git_production_tracking.to_dict()

        first_git_production_activation: dict[str, Any] | Unset = UNSET
        if not isinstance(self.first_git_production_activation, Unset):
            first_git_production_activation = self.first_git_production_activation.to_dict()

        rebuild: dict[str, Any] | Unset = UNSET
        if not isinstance(self.rebuild, Unset):
            rebuild = self.rebuild.to_dict()

        preview_verification: dict[str, Any] | Unset = UNSET
        if not isinstance(self.preview_verification, Unset):
            preview_verification = self.preview_verification.to_dict()

        preview_verifications_by_head: dict[str, Any] | Unset = UNSET
        if not isinstance(self.preview_verifications_by_head, Unset):
            preview_verifications_by_head = self.preview_verifications_by_head.to_dict()

        preview_fix_failed_deployment_id = self.preview_fix_failed_deployment_id

        preview_fix_publication: dict[str, Any] | Unset = UNSET
        if not isinstance(self.preview_fix_publication, Unset):
            preview_fix_publication = self.preview_fix_publication.to_dict()

        preview_route_publications: dict[str, Any] | Unset = UNSET
        if not isinstance(self.preview_route_publications, Unset):
            preview_route_publications = self.preview_route_publications.to_dict()

        preview_route_check_generation = self.preview_route_check_generation

        staged_preview_route_checks: dict[str, Any] | Unset = UNSET
        if not isinstance(self.staged_preview_route_checks, Unset):
            staged_preview_route_checks = self.staged_preview_route_checks.to_dict()

        staged_predecessor_deployment_id = self.staged_predecessor_deployment_id

        staged_response_path = self.staged_response_path

        staged_verification_workflow = self.staged_verification_workflow

        staged_check_policy_revision = self.staged_check_policy_revision

        staged_github_check: dict[str, Any] | Unset = UNSET
        if not isinstance(self.staged_github_check, Unset):
            staged_github_check = self.staged_github_check.to_dict()

        staged_browser_check_spec = self.staged_browser_check_spec

        staged_browser_check: dict[str, Any] | Unset = UNSET
        if not isinstance(self.staged_browser_check, Unset):
            staged_browser_check = self.staged_browser_check.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "current": current,
                "history": history,
            }
        )
        if current_started_at is not UNSET:
            field_dict["current_started_at"] = current_started_at
        if retry_requested_stage is not UNSET:
            field_dict["retry_requested_stage"] = retry_requested_stage
        if retry_restart_reason is not UNSET:
            field_dict["retry_restart_reason"] = retry_restart_reason
        if retry_intent is not UNSET:
            field_dict["retry_intent"] = retry_intent
        if dependency_gate is not UNSET:
            field_dict["dependency_gate"] = dependency_gate
        if build_dependency_gate is not UNSET:
            field_dict["build_dependency_gate"] = build_dependency_gate
        if hosting_verification is not UNSET:
            field_dict["hosting_verification"] = hosting_verification
        if preview_response_contract_sha256 is not UNSET:
            field_dict["preview_response_contract_sha256"] = preview_response_contract_sha256
        if first_git_production_preview_id is not UNSET:
            field_dict["first_git_production_preview_id"] = first_git_production_preview_id
        if first_git_production_proof is not UNSET:
            field_dict["first_git_production_proof"] = first_git_production_proof
        if first_git_production_resume_until is not UNSET:
            field_dict["first_git_production_resume_until"] = first_git_production_resume_until
        if first_git_production_tracking is not UNSET:
            field_dict["first_git_production_tracking"] = first_git_production_tracking
        if first_git_production_activation is not UNSET:
            field_dict["first_git_production_activation"] = first_git_production_activation
        if rebuild is not UNSET:
            field_dict["rebuild"] = rebuild
        if preview_verification is not UNSET:
            field_dict["preview_verification"] = preview_verification
        if preview_verifications_by_head is not UNSET:
            field_dict["preview_verifications_by_head"] = preview_verifications_by_head
        if preview_fix_failed_deployment_id is not UNSET:
            field_dict["preview_fix_failed_deployment_id"] = preview_fix_failed_deployment_id
        if preview_fix_publication is not UNSET:
            field_dict["preview_fix_publication"] = preview_fix_publication
        if preview_route_publications is not UNSET:
            field_dict["preview_route_publications"] = preview_route_publications
        if preview_route_check_generation is not UNSET:
            field_dict["preview_route_check_generation"] = preview_route_check_generation
        if staged_preview_route_checks is not UNSET:
            field_dict["staged_preview_route_checks"] = staged_preview_route_checks
        if staged_predecessor_deployment_id is not UNSET:
            field_dict["staged_predecessor_deployment_id"] = staged_predecessor_deployment_id
        if staged_response_path is not UNSET:
            field_dict["staged_response_path"] = staged_response_path
        if staged_verification_workflow is not UNSET:
            field_dict["staged_verification_workflow"] = staged_verification_workflow
        if staged_check_policy_revision is not UNSET:
            field_dict["staged_check_policy_revision"] = staged_check_policy_revision
        if staged_github_check is not UNSET:
            field_dict["staged_github_check"] = staged_github_check
        if staged_browser_check_spec is not UNSET:
            field_dict["staged_browser_check_spec"] = staged_browser_check_spec
        if staged_browser_check is not UNSET:
            field_dict["staged_browser_check"] = staged_browser_check

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.deployment_build_dependency_gate import DeploymentBuildDependencyGate
        from ..models.deployment_dependency_gate import DeploymentDependencyGate
        from ..models.deployment_hosting_verification import DeploymentHostingVerification
        from ..models.deployment_retry_intent import DeploymentRetryIntent
        from ..models.deployment_stage_history_entry import DeploymentStageHistoryEntry
        from ..models.deployment_stage_state_first_git_production_activation import (
            DeploymentStageStateFirstGitProductionActivation,
        )
        from ..models.deployment_stage_state_preview_fix_publication import DeploymentStageStatePreviewFixPublication
        from ..models.deployment_stage_state_preview_route_publications import (
            DeploymentStageStatePreviewRoutePublications,
        )
        from ..models.deployment_stage_state_preview_verifications_by_head import (
            DeploymentStageStatePreviewVerificationsByHead,
        )
        from ..models.deployment_stage_state_rebuild import DeploymentStageStateRebuild
        from ..models.deployment_stage_state_staged_github_check import DeploymentStageStateStagedGithubCheck
        from ..models.deployment_stage_state_staged_preview_route_checks import (
            DeploymentStageStateStagedPreviewRouteChecks,
        )
        from ..models.first_git_production_tracking import FirstGitProductionTracking
        from ..models.preview_browser_check import PreviewBrowserCheck
        from ..models.preview_verification_response import PreviewVerificationResponse

        d = dict(src_dict)
        current = check_deployment_stage_state_current(d.pop("current"))

        history = []
        _history = d.pop("history")
        for history_item_data in _history:
            history_item = DeploymentStageHistoryEntry.from_dict(history_item_data)

            history.append(history_item)

        def _parse_current_started_at(data: object) -> datetime.datetime | None | Unset:
            if data is None:
                return data
            if isinstance(data, Unset):
                return data
            try:
                if not isinstance(data, str):
                    raise TypeError()
                current_started_at_type_0 = datetime.datetime.fromisoformat(data)

                return current_started_at_type_0
            except (TypeError, ValueError, AttributeError, KeyError):
                pass
            return cast(datetime.datetime | None | Unset, data)

        current_started_at = _parse_current_started_at(d.pop("current_started_at", UNSET))

        _retry_requested_stage = d.pop("retry_requested_stage", UNSET)
        retry_requested_stage: DeploymentStageStateRetryRequestedStage | Unset
        if isinstance(_retry_requested_stage, Unset):
            retry_requested_stage = UNSET
        else:
            retry_requested_stage = check_deployment_stage_state_retry_requested_stage(_retry_requested_stage)

        retry_restart_reason = d.pop("retry_restart_reason", UNSET)

        _retry_intent = d.pop("retry_intent", UNSET)
        retry_intent: DeploymentRetryIntent | Unset
        if isinstance(_retry_intent, Unset):
            retry_intent = UNSET
        else:
            retry_intent = DeploymentRetryIntent.from_dict(_retry_intent)

        _dependency_gate = d.pop("dependency_gate", UNSET)
        dependency_gate: DeploymentDependencyGate | Unset
        if isinstance(_dependency_gate, Unset):
            dependency_gate = UNSET
        else:
            dependency_gate = DeploymentDependencyGate.from_dict(_dependency_gate)

        _build_dependency_gate = d.pop("build_dependency_gate", UNSET)
        build_dependency_gate: DeploymentBuildDependencyGate | Unset
        if isinstance(_build_dependency_gate, Unset):
            build_dependency_gate = UNSET
        else:
            build_dependency_gate = DeploymentBuildDependencyGate.from_dict(_build_dependency_gate)

        _hosting_verification = d.pop("hosting_verification", UNSET)
        hosting_verification: DeploymentHostingVerification | Unset
        if isinstance(_hosting_verification, Unset):
            hosting_verification = UNSET
        else:
            hosting_verification = DeploymentHostingVerification.from_dict(_hosting_verification)

        preview_response_contract_sha256 = d.pop("preview_response_contract_sha256", UNSET)

        _first_git_production_preview_id = d.pop("first_git_production_preview_id", UNSET)
        first_git_production_preview_id: UUID | Unset
        if isinstance(_first_git_production_preview_id, Unset):
            first_git_production_preview_id = UNSET
        else:
            first_git_production_preview_id = UUID(_first_git_production_preview_id)

        _first_git_production_proof = d.pop("first_git_production_proof", UNSET)
        first_git_production_proof: PreviewVerificationResponse | Unset
        if isinstance(_first_git_production_proof, Unset):
            first_git_production_proof = UNSET
        else:
            first_git_production_proof = PreviewVerificationResponse.from_dict(_first_git_production_proof)

        _first_git_production_resume_until = d.pop("first_git_production_resume_until", UNSET)
        first_git_production_resume_until: datetime.datetime | Unset
        if isinstance(_first_git_production_resume_until, Unset):
            first_git_production_resume_until = UNSET
        else:
            first_git_production_resume_until = datetime.datetime.fromisoformat(_first_git_production_resume_until)

        _first_git_production_tracking = d.pop("first_git_production_tracking", UNSET)
        first_git_production_tracking: FirstGitProductionTracking | Unset
        if isinstance(_first_git_production_tracking, Unset):
            first_git_production_tracking = UNSET
        else:
            first_git_production_tracking = FirstGitProductionTracking.from_dict(_first_git_production_tracking)

        _first_git_production_activation = d.pop("first_git_production_activation", UNSET)
        first_git_production_activation: DeploymentStageStateFirstGitProductionActivation | Unset
        if isinstance(_first_git_production_activation, Unset):
            first_git_production_activation = UNSET
        else:
            first_git_production_activation = DeploymentStageStateFirstGitProductionActivation.from_dict(
                _first_git_production_activation
            )

        _rebuild = d.pop("rebuild", UNSET)
        rebuild: DeploymentStageStateRebuild | Unset
        if isinstance(_rebuild, Unset):
            rebuild = UNSET
        else:
            rebuild = DeploymentStageStateRebuild.from_dict(_rebuild)

        _preview_verification = d.pop("preview_verification", UNSET)
        preview_verification: PreviewVerificationResponse | Unset
        if isinstance(_preview_verification, Unset):
            preview_verification = UNSET
        else:
            preview_verification = PreviewVerificationResponse.from_dict(_preview_verification)

        _preview_verifications_by_head = d.pop("preview_verifications_by_head", UNSET)
        preview_verifications_by_head: DeploymentStageStatePreviewVerificationsByHead | Unset
        if isinstance(_preview_verifications_by_head, Unset):
            preview_verifications_by_head = UNSET
        else:
            preview_verifications_by_head = DeploymentStageStatePreviewVerificationsByHead.from_dict(
                _preview_verifications_by_head
            )

        preview_fix_failed_deployment_id = d.pop("preview_fix_failed_deployment_id", UNSET)

        _preview_fix_publication = d.pop("preview_fix_publication", UNSET)
        preview_fix_publication: DeploymentStageStatePreviewFixPublication | Unset
        if isinstance(_preview_fix_publication, Unset):
            preview_fix_publication = UNSET
        else:
            preview_fix_publication = DeploymentStageStatePreviewFixPublication.from_dict(_preview_fix_publication)

        _preview_route_publications = d.pop("preview_route_publications", UNSET)
        preview_route_publications: DeploymentStageStatePreviewRoutePublications | Unset
        if isinstance(_preview_route_publications, Unset):
            preview_route_publications = UNSET
        else:
            preview_route_publications = DeploymentStageStatePreviewRoutePublications.from_dict(
                _preview_route_publications
            )

        preview_route_check_generation = d.pop("preview_route_check_generation", UNSET)

        _staged_preview_route_checks = d.pop("staged_preview_route_checks", UNSET)
        staged_preview_route_checks: DeploymentStageStateStagedPreviewRouteChecks | Unset
        if isinstance(_staged_preview_route_checks, Unset):
            staged_preview_route_checks = UNSET
        else:
            staged_preview_route_checks = DeploymentStageStateStagedPreviewRouteChecks.from_dict(
                _staged_preview_route_checks
            )

        staged_predecessor_deployment_id = d.pop("staged_predecessor_deployment_id", UNSET)

        staged_response_path = d.pop("staged_response_path", UNSET)

        staged_verification_workflow = d.pop("staged_verification_workflow", UNSET)

        staged_check_policy_revision = d.pop("staged_check_policy_revision", UNSET)

        _staged_github_check = d.pop("staged_github_check", UNSET)
        staged_github_check: DeploymentStageStateStagedGithubCheck | Unset
        if isinstance(_staged_github_check, Unset):
            staged_github_check = UNSET
        else:
            staged_github_check = DeploymentStageStateStagedGithubCheck.from_dict(_staged_github_check)

        staged_browser_check_spec = d.pop("staged_browser_check_spec", UNSET)

        _staged_browser_check = d.pop("staged_browser_check", UNSET)
        staged_browser_check: PreviewBrowserCheck | Unset
        if isinstance(_staged_browser_check, Unset):
            staged_browser_check = UNSET
        else:
            staged_browser_check = PreviewBrowserCheck.from_dict(_staged_browser_check)

        deployment_stage_state = cls(
            current=current,
            history=history,
            current_started_at=current_started_at,
            retry_requested_stage=retry_requested_stage,
            retry_restart_reason=retry_restart_reason,
            retry_intent=retry_intent,
            dependency_gate=dependency_gate,
            build_dependency_gate=build_dependency_gate,
            hosting_verification=hosting_verification,
            preview_response_contract_sha256=preview_response_contract_sha256,
            first_git_production_preview_id=first_git_production_preview_id,
            first_git_production_proof=first_git_production_proof,
            first_git_production_resume_until=first_git_production_resume_until,
            first_git_production_tracking=first_git_production_tracking,
            first_git_production_activation=first_git_production_activation,
            rebuild=rebuild,
            preview_verification=preview_verification,
            preview_verifications_by_head=preview_verifications_by_head,
            preview_fix_failed_deployment_id=preview_fix_failed_deployment_id,
            preview_fix_publication=preview_fix_publication,
            preview_route_publications=preview_route_publications,
            preview_route_check_generation=preview_route_check_generation,
            staged_preview_route_checks=staged_preview_route_checks,
            staged_predecessor_deployment_id=staged_predecessor_deployment_id,
            staged_response_path=staged_response_path,
            staged_verification_workflow=staged_verification_workflow,
            staged_check_policy_revision=staged_check_policy_revision,
            staged_github_check=staged_github_check,
            staged_browser_check_spec=staged_browser_check_spec,
            staged_browser_check=staged_browser_check,
        )

        deployment_stage_state.additional_properties = d
        return deployment_stage_state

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
