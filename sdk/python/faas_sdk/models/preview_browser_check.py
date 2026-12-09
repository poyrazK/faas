from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.preview_browser_check_outcome import PreviewBrowserCheckOutcome, check_preview_browser_check_outcome
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.preview_browser_request_failure import PreviewBrowserRequestFailure
    from ..models.preview_browser_workload import PreviewBrowserWorkload


T = TypeVar("T", bound="PreviewBrowserCheck")


@_attrs_define
class PreviewBrowserCheck:
    """Browser verification tied to the selected release or PR workload set and GitHub Actions run."""

    commit_sha: str
    deployment_id: str
    outcome: PreviewBrowserCheckOutcome
    workflow_run_id: str
    updated_at: datetime.datetime
    id: UUID | Unset = UNSET
    repository: str | Unset = UNSET
    spec: str | Unset = UNSET
    spec_sha256: str | Unset = UNSET
    """SHA-256 of the committed Playwright spec."""
    workloads: list[PreviewBrowserWorkload] | Unset = UNSET
    observed_deployment_id: str | Unset = UNSET
    observed_workloads: list[str] | Unset = UNSET
    run_attempt: int | Unset = UNSET
    first_failure: str | Unset = UNSET
    failed_request: PreviewBrowserRequestFailure | Unset = UNSET
    """The first failed GET observed under the browser grant. Present with preview diagnostic access."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        commit_sha = self.commit_sha

        deployment_id = self.deployment_id

        outcome: str = self.outcome

        workflow_run_id = self.workflow_run_id

        updated_at = self.updated_at.isoformat()

        id: str | Unset = UNSET
        if not isinstance(self.id, Unset):
            id = str(self.id)

        repository = self.repository

        spec = self.spec

        spec_sha256 = self.spec_sha256

        workloads: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.workloads, Unset):
            workloads = []
            for workloads_item_data in self.workloads:
                workloads_item = workloads_item_data.to_dict()
                workloads.append(workloads_item)

        observed_deployment_id = self.observed_deployment_id

        observed_workloads: list[str] | Unset = UNSET
        if not isinstance(self.observed_workloads, Unset):
            observed_workloads = self.observed_workloads

        run_attempt = self.run_attempt

        first_failure = self.first_failure

        failed_request: dict[str, Any] | Unset = UNSET
        if not isinstance(self.failed_request, Unset):
            failed_request = self.failed_request.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "commit_sha": commit_sha,
                "deployment_id": deployment_id,
                "outcome": outcome,
                "workflow_run_id": workflow_run_id,
                "updated_at": updated_at,
            }
        )
        if id is not UNSET:
            field_dict["id"] = id
        if repository is not UNSET:
            field_dict["repository"] = repository
        if spec is not UNSET:
            field_dict["spec"] = spec
        if spec_sha256 is not UNSET:
            field_dict["spec_sha256"] = spec_sha256
        if workloads is not UNSET:
            field_dict["workloads"] = workloads
        if observed_deployment_id is not UNSET:
            field_dict["observed_deployment_id"] = observed_deployment_id
        if observed_workloads is not UNSET:
            field_dict["observed_workloads"] = observed_workloads
        if run_attempt is not UNSET:
            field_dict["run_attempt"] = run_attempt
        if first_failure is not UNSET:
            field_dict["first_failure"] = first_failure
        if failed_request is not UNSET:
            field_dict["failed_request"] = failed_request

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.preview_browser_request_failure import PreviewBrowserRequestFailure
        from ..models.preview_browser_workload import PreviewBrowserWorkload

        d = dict(src_dict)
        commit_sha = d.pop("commit_sha")

        deployment_id = d.pop("deployment_id")

        outcome = check_preview_browser_check_outcome(d.pop("outcome"))

        workflow_run_id = d.pop("workflow_run_id")

        updated_at = datetime.datetime.fromisoformat(d.pop("updated_at"))

        _id = d.pop("id", UNSET)
        id: UUID | Unset
        if isinstance(_id, Unset):
            id = UNSET
        else:
            id = UUID(_id)

        repository = d.pop("repository", UNSET)

        spec = d.pop("spec", UNSET)

        spec_sha256 = d.pop("spec_sha256", UNSET)

        _workloads = d.pop("workloads", UNSET)
        workloads: list[PreviewBrowserWorkload] | Unset = UNSET
        if _workloads is not UNSET:
            workloads = []
            for workloads_item_data in _workloads:
                workloads_item = PreviewBrowserWorkload.from_dict(workloads_item_data)

                workloads.append(workloads_item)

        observed_deployment_id = d.pop("observed_deployment_id", UNSET)

        observed_workloads = cast(list[str], d.pop("observed_workloads", UNSET))

        run_attempt = d.pop("run_attempt", UNSET)

        first_failure = d.pop("first_failure", UNSET)

        _failed_request = d.pop("failed_request", UNSET)
        failed_request: PreviewBrowserRequestFailure | Unset
        if isinstance(_failed_request, Unset):
            failed_request = UNSET
        else:
            failed_request = PreviewBrowserRequestFailure.from_dict(_failed_request)

        preview_browser_check = cls(
            commit_sha=commit_sha,
            deployment_id=deployment_id,
            outcome=outcome,
            workflow_run_id=workflow_run_id,
            updated_at=updated_at,
            id=id,
            repository=repository,
            spec=spec,
            spec_sha256=spec_sha256,
            workloads=workloads,
            observed_deployment_id=observed_deployment_id,
            observed_workloads=observed_workloads,
            run_attempt=run_attempt,
            first_failure=first_failure,
            failed_request=failed_request,
        )

        preview_browser_check.additional_properties = d
        return preview_browser_check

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
