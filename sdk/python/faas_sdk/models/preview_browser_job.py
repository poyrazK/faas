from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="PreviewBrowserJob")


@_attrs_define
class PreviewBrowserJob:
    """GitHub Actions attempt associated with a selected preview release. Browser check evidence is reported separately."""

    status: str
    """ Status of the GitHub job, such as queued, running, cancelled, or failed_before_report. """
    url: str
    """ GitHub link for the specific job or workflow attempt. """
    attempt: int
    deployment_id: str
    """ Exact Gregale release that triggered this attempt. """
    parent_app: str
    """ Parent app slug of the triggering workload. """
    preview: str
    """ Preview slug of the triggering workload. """
    run_id: str | Unset = UNSET
    job_id: str | Unset = UNSET
    github_deployment_id: str | Unset = UNSET
    failed_step: str | Unset = UNSET
    """ First failing GitHub job step, when available. """
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status = self.status

        url = self.url

        attempt = self.attempt

        deployment_id = self.deployment_id

        parent_app = self.parent_app

        preview = self.preview

        run_id = self.run_id

        job_id = self.job_id

        github_deployment_id = self.github_deployment_id

        failed_step = self.failed_step

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "url": url,
                "attempt": attempt,
                "deployment_id": deployment_id,
                "parent_app": parent_app,
                "preview": preview,
            }
        )
        if run_id is not UNSET:
            field_dict["run_id"] = run_id
        if job_id is not UNSET:
            field_dict["job_id"] = job_id
        if github_deployment_id is not UNSET:
            field_dict["github_deployment_id"] = github_deployment_id
        if failed_step is not UNSET:
            field_dict["failed_step"] = failed_step

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        status = d.pop("status")

        url = d.pop("url")

        attempt = d.pop("attempt")

        deployment_id = d.pop("deployment_id")

        parent_app = d.pop("parent_app")

        preview = d.pop("preview")

        run_id = d.pop("run_id", UNSET)

        job_id = d.pop("job_id", UNSET)

        github_deployment_id = d.pop("github_deployment_id", UNSET)

        failed_step = d.pop("failed_step", UNSET)

        preview_browser_job = cls(
            status=status,
            url=url,
            attempt=attempt,
            deployment_id=deployment_id,
            parent_app=parent_app,
            preview=preview,
            run_id=run_id,
            job_id=job_id,
            github_deployment_id=github_deployment_id,
            failed_step=failed_step,
        )

        preview_browser_job.additional_properties = d
        return preview_browser_job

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
