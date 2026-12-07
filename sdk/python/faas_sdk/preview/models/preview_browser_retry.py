from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.preview_browser_job import PreviewBrowserJob
    from ..models.preview_browser_workload import PreviewBrowserWorkload


T = TypeVar("T", bound="PreviewBrowserRetry")


@_attrs_define
class PreviewBrowserRetry:
    """Expiring retry review with a durable receipt after submission."""

    plan_id: str
    preview: str
    parent_app: str
    repository: str
    workflow: str
    commit_sha: str
    job: PreviewBrowserJob
    """ GitHub Actions attempt associated with a selected preview release. Browser check evidence is reported
    separately. """
    workloads: list[PreviewBrowserWorkload]
    status: str
    """ One of planned, accepted, outcome_unknown, attempt_observed, or rejected. """
    expires_at: datetime.datetime
    next_attempt: int
    attempt_url: str | Unset = UNSET
    """ GitHub URL for the next attempt after it has been observed. """
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        plan_id = self.plan_id

        preview = self.preview

        parent_app = self.parent_app

        repository = self.repository

        workflow = self.workflow

        commit_sha = self.commit_sha

        job = self.job.to_dict()

        workloads = []
        for workloads_item_data in self.workloads:
            workloads_item = workloads_item_data.to_dict()
            workloads.append(workloads_item)

        status = self.status

        expires_at = self.expires_at.isoformat()

        next_attempt = self.next_attempt

        attempt_url = self.attempt_url

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "plan_id": plan_id,
                "preview": preview,
                "parent_app": parent_app,
                "repository": repository,
                "workflow": workflow,
                "commit_sha": commit_sha,
                "job": job,
                "workloads": workloads,
                "status": status,
                "expires_at": expires_at,
                "next_attempt": next_attempt,
            }
        )
        if attempt_url is not UNSET:
            field_dict["attempt_url"] = attempt_url

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.preview_browser_job import PreviewBrowserJob
        from ..models.preview_browser_workload import PreviewBrowserWorkload

        d = dict(src_dict)
        plan_id = d.pop("plan_id")

        preview = d.pop("preview")

        parent_app = d.pop("parent_app")

        repository = d.pop("repository")

        workflow = d.pop("workflow")

        commit_sha = d.pop("commit_sha")

        job = PreviewBrowserJob.from_dict(d.pop("job"))

        workloads = []
        _workloads = d.pop("workloads")
        for workloads_item_data in _workloads:
            workloads_item = PreviewBrowserWorkload.from_dict(workloads_item_data)

            workloads.append(workloads_item)

        status = d.pop("status")

        expires_at = datetime.datetime.fromisoformat(d.pop("expires_at"))

        next_attempt = d.pop("next_attempt")

        attempt_url = d.pop("attempt_url", UNSET)

        preview_browser_retry = cls(
            plan_id=plan_id,
            preview=preview,
            parent_app=parent_app,
            repository=repository,
            workflow=workflow,
            commit_sha=commit_sha,
            job=job,
            workloads=workloads,
            status=status,
            expires_at=expires_at,
            next_attempt=next_attempt,
            attempt_url=attempt_url,
        )

        preview_browser_retry.additional_properties = d
        return preview_browser_retry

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
