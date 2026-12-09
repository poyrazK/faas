from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.preview_request_evidence_logs_status import (
    PreviewRequestEvidenceLogsStatus,
    check_preview_request_evidence_logs_status,
)
from ..models.preview_request_evidence_method import PreviewRequestEvidenceMethod, check_preview_request_evidence_method

if TYPE_CHECKING:
    from ..models.debug_evidence_log_line import DebugEvidenceLogLine


T = TypeVar("T", bound="PreviewRequestEvidence")


@_attrs_define
class PreviewRequestEvidence:
    """Captured HTTP evidence and correlated runtime logs for one private preview request."""

    app: str
    """Production parent app slug."""
    workload_app: str
    """Production workload app slug."""
    deployment_id: str
    """Deployment UUID recorded on the retained preview request."""
    request_id: str
    app_id: str
    workload_app_id: str
    trace_id: str
    commit_sha: str
    observed_at: datetime.datetime
    method: PreviewRequestEvidenceMethod
    http_status: int
    latency_ms: int
    logs: list[DebugEvidenceLogLine]
    logs_status: PreviewRequestEvidenceLogsStatus
    logs_truncated: bool
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app = self.app

        workload_app = self.workload_app

        deployment_id = self.deployment_id

        request_id = self.request_id

        app_id = self.app_id

        workload_app_id = self.workload_app_id

        trace_id = self.trace_id

        commit_sha = self.commit_sha

        observed_at = self.observed_at.isoformat()

        method: str = self.method

        http_status = self.http_status

        latency_ms = self.latency_ms

        logs = []
        for logs_item_data in self.logs:
            logs_item = logs_item_data.to_dict()
            logs.append(logs_item)

        logs_status: str = self.logs_status

        logs_truncated = self.logs_truncated

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app": app,
                "workload_app": workload_app,
                "deployment_id": deployment_id,
                "request_id": request_id,
                "app_id": app_id,
                "workload_app_id": workload_app_id,
                "trace_id": trace_id,
                "commit_sha": commit_sha,
                "observed_at": observed_at,
                "method": method,
                "http_status": http_status,
                "latency_ms": latency_ms,
                "logs": logs,
                "logs_status": logs_status,
                "logs_truncated": logs_truncated,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.debug_evidence_log_line import DebugEvidenceLogLine

        d = dict(src_dict)
        app = d.pop("app")

        workload_app = d.pop("workload_app")

        deployment_id = d.pop("deployment_id")

        request_id = d.pop("request_id")

        app_id = d.pop("app_id")

        workload_app_id = d.pop("workload_app_id")

        trace_id = d.pop("trace_id")

        commit_sha = d.pop("commit_sha")

        observed_at = datetime.datetime.fromisoformat(d.pop("observed_at"))

        method = check_preview_request_evidence_method(d.pop("method"))

        http_status = d.pop("http_status")

        latency_ms = d.pop("latency_ms")

        logs = []
        _logs = d.pop("logs")
        for logs_item_data in _logs:
            logs_item = DebugEvidenceLogLine.from_dict(logs_item_data)

            logs.append(logs_item)

        logs_status = check_preview_request_evidence_logs_status(d.pop("logs_status"))

        logs_truncated = d.pop("logs_truncated")

        preview_request_evidence = cls(
            app=app,
            workload_app=workload_app,
            deployment_id=deployment_id,
            request_id=request_id,
            app_id=app_id,
            workload_app_id=workload_app_id,
            trace_id=trace_id,
            commit_sha=commit_sha,
            observed_at=observed_at,
            method=method,
            http_status=http_status,
            latency_ms=latency_ms,
            logs=logs,
            logs_status=logs_status,
            logs_truncated=logs_truncated,
        )

        preview_request_evidence.additional_properties = d
        return preview_request_evidence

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
