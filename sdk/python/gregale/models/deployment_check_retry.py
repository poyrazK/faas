from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.deployment_check_retry_status import DeploymentCheckRetryStatus, check_deployment_check_retry_status
from ..types import UNSET, Unset

T = TypeVar("T", bound="DeploymentCheckRetry")


@_attrs_define
class DeploymentCheckRetry:
    """The reviewed retry or accepted retry receipt for an exact staged check."""

    retry_id: UUID
    app: str
    deployment_id: UUID
    policy_revision: int
    selector: str
    repository: str
    commit_sha: str
    run_id: str
    job_id: str
    attempt: int
    run_url: str
    status: DeploymentCheckRetryStatus
    expires_at: datetime.datetime
    """Time until which a planned retry can be applied. Claimed receipts remain readable."""
    observed_attempt: int | Unset = UNSET
    attempt_url: str | Unset = UNSET
    reason: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        retry_id = str(self.retry_id)

        app = self.app

        deployment_id = str(self.deployment_id)

        policy_revision = self.policy_revision

        selector = self.selector

        repository = self.repository

        commit_sha = self.commit_sha

        run_id = self.run_id

        job_id = self.job_id

        attempt = self.attempt

        run_url = self.run_url

        status: str = self.status

        expires_at = self.expires_at.isoformat()

        observed_attempt = self.observed_attempt

        attempt_url = self.attempt_url

        reason = self.reason

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "retry_id": retry_id,
                "app": app,
                "deployment_id": deployment_id,
                "policy_revision": policy_revision,
                "selector": selector,
                "repository": repository,
                "commit_sha": commit_sha,
                "run_id": run_id,
                "job_id": job_id,
                "attempt": attempt,
                "run_url": run_url,
                "status": status,
                "expires_at": expires_at,
            }
        )
        if observed_attempt is not UNSET:
            field_dict["observed_attempt"] = observed_attempt
        if attempt_url is not UNSET:
            field_dict["attempt_url"] = attempt_url
        if reason is not UNSET:
            field_dict["reason"] = reason

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        retry_id = UUID(d.pop("retry_id"))

        app = d.pop("app")

        deployment_id = UUID(d.pop("deployment_id"))

        policy_revision = d.pop("policy_revision")

        selector = d.pop("selector")

        repository = d.pop("repository")

        commit_sha = d.pop("commit_sha")

        run_id = d.pop("run_id")

        job_id = d.pop("job_id")

        attempt = d.pop("attempt")

        run_url = d.pop("run_url")

        status = check_deployment_check_retry_status(d.pop("status"))

        expires_at = datetime.datetime.fromisoformat(d.pop("expires_at"))

        observed_attempt = d.pop("observed_attempt", UNSET)

        attempt_url = d.pop("attempt_url", UNSET)

        reason = d.pop("reason", UNSET)

        deployment_check_retry = cls(
            retry_id=retry_id,
            app=app,
            deployment_id=deployment_id,
            policy_revision=policy_revision,
            selector=selector,
            repository=repository,
            commit_sha=commit_sha,
            run_id=run_id,
            job_id=job_id,
            attempt=attempt,
            run_url=run_url,
            status=status,
            expires_at=expires_at,
            observed_attempt=observed_attempt,
            attempt_url=attempt_url,
            reason=reason,
        )

        deployment_check_retry.additional_properties = d
        return deployment_check_retry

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
