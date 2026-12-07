from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="PreviewRouteObservation")


@_attrs_define
class PreviewRouteObservation:
    """An HTTP observation tied to one deployment and commit."""

    app: str
    """Production parent app slug."""
    workload_app: str
    """Production workload app slug."""
    deployment_id: str
    """Deployment UUID recorded on the retained preview request."""
    request_id: str
    commit_sha: str
    http_status: int
    observed_at: datetime.datetime
    evidence_url: str
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app = self.app

        workload_app = self.workload_app

        deployment_id = self.deployment_id

        request_id = self.request_id

        commit_sha = self.commit_sha

        http_status = self.http_status

        observed_at = self.observed_at.isoformat()

        evidence_url = self.evidence_url

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app": app,
                "workload_app": workload_app,
                "deployment_id": deployment_id,
                "request_id": request_id,
                "commit_sha": commit_sha,
                "http_status": http_status,
                "observed_at": observed_at,
                "evidence_url": evidence_url,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        app = d.pop("app")

        workload_app = d.pop("workload_app")

        deployment_id = d.pop("deployment_id")

        request_id = d.pop("request_id")

        commit_sha = d.pop("commit_sha")

        http_status = d.pop("http_status")

        observed_at = datetime.datetime.fromisoformat(d.pop("observed_at"))

        evidence_url = d.pop("evidence_url")

        preview_route_observation = cls(
            app=app,
            workload_app=workload_app,
            deployment_id=deployment_id,
            request_id=request_id,
            commit_sha=commit_sha,
            http_status=http_status,
            observed_at=observed_at,
            evidence_url=evidence_url,
        )

        preview_route_observation.additional_properties = d
        return preview_route_observation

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
