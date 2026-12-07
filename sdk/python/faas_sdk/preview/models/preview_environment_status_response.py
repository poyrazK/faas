from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.preview_environment_status_response_phase import (
    PreviewEnvironmentStatusResponsePhase,
    check_preview_environment_status_response_phase,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.preview_browser_check import PreviewBrowserCheck
    from ..models.preview_browser_setup import PreviewBrowserSetup
    from ..models.preview_environment_diagnosis import PreviewEnvironmentDiagnosis
    from ..models.preview_environment_member_response import (
        PreviewEnvironmentMemberResponse,
    )
    from ..models.preview_feedback import PreviewFeedback
    from ..models.preview_reproduction_plan import PreviewReproductionPlan


T = TypeVar("T", bound="PreviewEnvironmentStatusResponse")


@_attrs_define
class PreviewEnvironmentStatusResponse:
    """Aggregate current-head readiness for a recorded GitHub PR preview workload set."""

    root_slug: str
    """ Root preview slug, empty in a non-root workload view. """
    repo_full_name: str
    pr_number: int
    commit_sha: str
    phase: PreviewEnvironmentStatusResponsePhase
    ready: bool
    summary: str
    live_workloads: int
    total_workloads: int
    members: list[PreviewEnvironmentMemberResponse]
    diagnosis: PreviewEnvironmentDiagnosis | Unset = UNSET
    """ Read-only diagnosis for the recorded PR head. """
    reproduction: PreviewReproductionPlan | Unset = UNSET
    """ Local development handoff for a recorded single-app GitHub PR head. Configuration includes key names only.
    """
    feedback: PreviewFeedback | Unset = UNSET
    """ Private, bounded review threads for the recorded PR preview. Requires app read scope. """
    browser_check_required: bool | Unset = UNSET
    """ Preview readiness requires a passing browser check. """
    browser_check: PreviewBrowserCheck | Unset = UNSET
    """ Browser verification tied to the selected release or PR workload set and GitHub Actions run. """
    browser_check_setup: PreviewBrowserSetup | Unset = UNSET
    """ Setup status for an advisory preview environment browser check. """
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        root_slug = self.root_slug

        repo_full_name = self.repo_full_name

        pr_number = self.pr_number

        commit_sha = self.commit_sha

        phase: str = self.phase

        ready = self.ready

        summary = self.summary

        live_workloads = self.live_workloads

        total_workloads = self.total_workloads

        members = []
        for members_item_data in self.members:
            members_item = members_item_data.to_dict()
            members.append(members_item)

        diagnosis: dict[str, Any] | Unset = UNSET
        if not isinstance(self.diagnosis, Unset):
            diagnosis = self.diagnosis.to_dict()

        reproduction: dict[str, Any] | Unset = UNSET
        if not isinstance(self.reproduction, Unset):
            reproduction = self.reproduction.to_dict()

        feedback: dict[str, Any] | Unset = UNSET
        if not isinstance(self.feedback, Unset):
            feedback = self.feedback.to_dict()

        browser_check_required = self.browser_check_required

        browser_check: dict[str, Any] | Unset = UNSET
        if not isinstance(self.browser_check, Unset):
            browser_check = self.browser_check.to_dict()

        browser_check_setup: dict[str, Any] | Unset = UNSET
        if not isinstance(self.browser_check_setup, Unset):
            browser_check_setup = self.browser_check_setup.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "root_slug": root_slug,
                "repo_full_name": repo_full_name,
                "pr_number": pr_number,
                "commit_sha": commit_sha,
                "phase": phase,
                "ready": ready,
                "summary": summary,
                "live_workloads": live_workloads,
                "total_workloads": total_workloads,
                "members": members,
            }
        )
        if diagnosis is not UNSET:
            field_dict["diagnosis"] = diagnosis
        if reproduction is not UNSET:
            field_dict["reproduction"] = reproduction
        if feedback is not UNSET:
            field_dict["feedback"] = feedback
        if browser_check_required is not UNSET:
            field_dict["browser_check_required"] = browser_check_required
        if browser_check is not UNSET:
            field_dict["browser_check"] = browser_check
        if browser_check_setup is not UNSET:
            field_dict["browser_check_setup"] = browser_check_setup

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.preview_browser_check import PreviewBrowserCheck
        from ..models.preview_browser_setup import PreviewBrowserSetup
        from ..models.preview_environment_diagnosis import PreviewEnvironmentDiagnosis
        from ..models.preview_environment_member_response import (
            PreviewEnvironmentMemberResponse,
        )
        from ..models.preview_feedback import PreviewFeedback
        from ..models.preview_reproduction_plan import PreviewReproductionPlan

        d = dict(src_dict)
        root_slug = d.pop("root_slug")

        repo_full_name = d.pop("repo_full_name")

        pr_number = d.pop("pr_number")

        commit_sha = d.pop("commit_sha")

        phase = check_preview_environment_status_response_phase(d.pop("phase"))

        ready = d.pop("ready")

        summary = d.pop("summary")

        live_workloads = d.pop("live_workloads")

        total_workloads = d.pop("total_workloads")

        members = []
        _members = d.pop("members")
        for members_item_data in _members:
            members_item = PreviewEnvironmentMemberResponse.from_dict(members_item_data)

            members.append(members_item)

        _diagnosis = d.pop("diagnosis", UNSET)
        diagnosis: PreviewEnvironmentDiagnosis | Unset
        if isinstance(_diagnosis, Unset):
            diagnosis = UNSET
        else:
            diagnosis = PreviewEnvironmentDiagnosis.from_dict(_diagnosis)

        _reproduction = d.pop("reproduction", UNSET)
        reproduction: PreviewReproductionPlan | Unset
        if isinstance(_reproduction, Unset):
            reproduction = UNSET
        else:
            reproduction = PreviewReproductionPlan.from_dict(_reproduction)

        _feedback = d.pop("feedback", UNSET)
        feedback: PreviewFeedback | Unset
        if isinstance(_feedback, Unset):
            feedback = UNSET
        else:
            feedback = PreviewFeedback.from_dict(_feedback)

        browser_check_required = d.pop("browser_check_required", UNSET)

        _browser_check = d.pop("browser_check", UNSET)
        browser_check: PreviewBrowserCheck | Unset
        if isinstance(_browser_check, Unset):
            browser_check = UNSET
        else:
            browser_check = PreviewBrowserCheck.from_dict(_browser_check)

        _browser_check_setup = d.pop("browser_check_setup", UNSET)
        browser_check_setup: PreviewBrowserSetup | Unset
        if isinstance(_browser_check_setup, Unset):
            browser_check_setup = UNSET
        else:
            browser_check_setup = PreviewBrowserSetup.from_dict(_browser_check_setup)

        preview_environment_status_response = cls(
            root_slug=root_slug,
            repo_full_name=repo_full_name,
            pr_number=pr_number,
            commit_sha=commit_sha,
            phase=phase,
            ready=ready,
            summary=summary,
            live_workloads=live_workloads,
            total_workloads=total_workloads,
            members=members,
            diagnosis=diagnosis,
            reproduction=reproduction,
            feedback=feedback,
            browser_check_required=browser_check_required,
            browser_check=browser_check,
            browser_check_setup=browser_check_setup,
        )

        preview_environment_status_response.additional_properties = d
        return preview_environment_status_response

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
