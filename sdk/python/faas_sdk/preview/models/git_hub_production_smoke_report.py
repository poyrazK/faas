from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.git_hub_production_smoke_report_status import (
    GitHubProductionSmokeReportStatus,
    check_git_hub_production_smoke_report_status,
)

T = TypeVar("T", bound="GitHubProductionSmokeReport")


@_attrs_define
class GitHubProductionSmokeReport:
    """GitHub job and response evidence reported for an exact production smoke attempt."""

    deployment_id: UUID
    event_id: str
    verification_attempt_id: str
    github_deployment_id: str
    status: GitHubProductionSmokeReportStatus
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        deployment_id = str(self.deployment_id)

        event_id = self.event_id

        verification_attempt_id = self.verification_attempt_id

        github_deployment_id = self.github_deployment_id

        status: str = self.status

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "deployment_id": deployment_id,
                "event_id": event_id,
                "verification_attempt_id": verification_attempt_id,
                "github_deployment_id": github_deployment_id,
                "status": status,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        deployment_id = UUID(d.pop("deployment_id"))

        event_id = d.pop("event_id")

        verification_attempt_id = d.pop("verification_attempt_id")

        github_deployment_id = d.pop("github_deployment_id")

        status = check_git_hub_production_smoke_report_status(d.pop("status"))

        git_hub_production_smoke_report = cls(
            deployment_id=deployment_id,
            event_id=event_id,
            verification_attempt_id=verification_attempt_id,
            github_deployment_id=github_deployment_id,
            status=status,
        )

        git_hub_production_smoke_report.additional_properties = d
        return git_hub_production_smoke_report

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
