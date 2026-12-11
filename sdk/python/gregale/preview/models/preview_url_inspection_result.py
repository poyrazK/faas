from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.preview_inspection_result_method import (
    PreviewInspectionResultMethod,
    check_preview_inspection_result_method,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.preview_inspection_replay import PreviewInspectionReplay
    from ..models.preview_request_trace import PreviewRequestTrace


T = TypeVar("T", bound="PreviewURLInspectionResult")


@_attrs_define
class PreviewURLInspectionResult:
    """The exact preview deployment and any recorded inspection response."""

    root_slug: str
    pr_number: int
    commit_sha: str
    """Commit of the workload deployment that answered."""
    deployment_id: str
    method: PreviewInspectionResultMethod
    path: str
    http_status: int
    body: str
    """Untrusted application response text. Empty for HEAD."""
    body_truncated: bool
    recheck: PreviewInspectionReplay
    """Replay evidence from a bounded request to the selected preview workload."""
    pr_head_sha: str | Unset = UNSET
    """Recorded PR head at selection time."""
    workload: str | Unset = UNSET
    """Recorded workload name."""
    workload_app: str | Unset = UNSET
    """Production app slug of the selected workload."""
    workload_app_id: str | Unset = UNSET
    """Immutable production app UUID of the selected workload."""
    trace: PreviewRequestTrace | Unset = UNSET
    """Correlation data for an individual request captured by the preview gateway."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        root_slug = self.root_slug

        pr_number = self.pr_number

        commit_sha = self.commit_sha

        deployment_id = self.deployment_id

        method: str = self.method

        path = self.path

        http_status = self.http_status

        body = self.body

        body_truncated = self.body_truncated

        recheck = self.recheck.to_dict()

        pr_head_sha = self.pr_head_sha

        workload = self.workload

        workload_app = self.workload_app

        workload_app_id = self.workload_app_id

        trace: dict[str, Any] | Unset = UNSET
        if not isinstance(self.trace, Unset):
            trace = self.trace.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "root_slug": root_slug,
                "pr_number": pr_number,
                "commit_sha": commit_sha,
                "deployment_id": deployment_id,
                "method": method,
                "path": path,
                "http_status": http_status,
                "body": body,
                "body_truncated": body_truncated,
                "recheck": recheck,
            }
        )
        if pr_head_sha is not UNSET:
            field_dict["pr_head_sha"] = pr_head_sha
        if workload is not UNSET:
            field_dict["workload"] = workload
        if workload_app is not UNSET:
            field_dict["workload_app"] = workload_app
        if workload_app_id is not UNSET:
            field_dict["workload_app_id"] = workload_app_id
        if trace is not UNSET:
            field_dict["trace"] = trace

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.preview_inspection_replay import PreviewInspectionReplay
        from ..models.preview_request_trace import PreviewRequestTrace

        d = dict(src_dict)
        root_slug = d.pop("root_slug")

        pr_number = d.pop("pr_number")

        commit_sha = d.pop("commit_sha")

        deployment_id = d.pop("deployment_id")

        method = check_preview_inspection_result_method(d.pop("method"))

        path = d.pop("path")

        http_status = d.pop("http_status")

        body = d.pop("body")

        body_truncated = d.pop("body_truncated")

        recheck = PreviewInspectionReplay.from_dict(d.pop("recheck"))

        pr_head_sha = d.pop("pr_head_sha", UNSET)

        workload = d.pop("workload", UNSET)

        workload_app = d.pop("workload_app", UNSET)

        workload_app_id = d.pop("workload_app_id", UNSET)

        _trace = d.pop("trace", UNSET)
        trace: PreviewRequestTrace | Unset
        if isinstance(_trace, Unset):
            trace = UNSET
        else:
            trace = PreviewRequestTrace.from_dict(_trace)

        preview_url_inspection_result = cls(
            root_slug=root_slug,
            pr_number=pr_number,
            commit_sha=commit_sha,
            deployment_id=deployment_id,
            method=method,
            path=path,
            http_status=http_status,
            body=body,
            body_truncated=body_truncated,
            recheck=recheck,
            pr_head_sha=pr_head_sha,
            workload=workload,
            workload_app=workload_app,
            workload_app_id=workload_app_id,
            trace=trace,
        )

        preview_url_inspection_result.additional_properties = d
        return preview_url_inspection_result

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
