from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.git_hub_release_check_evidence_status import (
    GitHubReleaseCheckEvidenceStatus,
    check_git_hub_release_check_evidence_status,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="GitHubReleaseCheckEvidence")


@_attrs_define
class GitHubReleaseCheckEvidence:
    """The recorded GitHub job verdict associated with a pinned release."""

    workflow: str
    job: str
    status: GitHubReleaseCheckEvidenceStatus
    commit_sha: str
    run_url: str | Unset = UNSET
    attempt: int | Unset = UNSET
    deployment_id: UUID | Unset = UNSET
    """The exact candidate when the job is configured for deployment-specific checks."""
    retryable: bool | Unset = UNSET
    """The provider exposed a failed job that can be reviewed for retry."""
    deployment_attestation_missing: bool | Unset = UNSET
    """The completed GitHub job passed without a recorded grant for the exact staged deployment."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        workflow = self.workflow

        job = self.job

        status: str = self.status

        commit_sha = self.commit_sha

        run_url = self.run_url

        attempt = self.attempt

        deployment_id: str | Unset = UNSET
        if not isinstance(self.deployment_id, Unset):
            deployment_id = str(self.deployment_id)

        retryable = self.retryable

        deployment_attestation_missing = self.deployment_attestation_missing

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "workflow": workflow,
                "job": job,
                "status": status,
                "commit_sha": commit_sha,
            }
        )
        if run_url is not UNSET:
            field_dict["run_url"] = run_url
        if attempt is not UNSET:
            field_dict["attempt"] = attempt
        if deployment_id is not UNSET:
            field_dict["deployment_id"] = deployment_id
        if retryable is not UNSET:
            field_dict["retryable"] = retryable
        if deployment_attestation_missing is not UNSET:
            field_dict["deployment_attestation_missing"] = deployment_attestation_missing

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        workflow = d.pop("workflow")

        job = d.pop("job")

        status = check_git_hub_release_check_evidence_status(d.pop("status"))

        commit_sha = d.pop("commit_sha")

        run_url = d.pop("run_url", UNSET)

        attempt = d.pop("attempt", UNSET)

        _deployment_id = d.pop("deployment_id", UNSET)
        deployment_id: UUID | Unset
        if isinstance(_deployment_id, Unset):
            deployment_id = UNSET
        else:
            deployment_id = UUID(_deployment_id)

        retryable = d.pop("retryable", UNSET)

        deployment_attestation_missing = d.pop("deployment_attestation_missing", UNSET)

        git_hub_release_check_evidence = cls(
            workflow=workflow,
            job=job,
            status=status,
            commit_sha=commit_sha,
            run_url=run_url,
            attempt=attempt,
            deployment_id=deployment_id,
            retryable=retryable,
            deployment_attestation_missing=deployment_attestation_missing,
        )

        git_hub_release_check_evidence.additional_properties = d
        return git_hub_release_check_evidence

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
