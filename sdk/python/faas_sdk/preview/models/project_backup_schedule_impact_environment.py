from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_backup_schedule_impact_environment_backup_status import (
    ProjectBackupScheduleImpactEnvironmentBackupStatus,
    check_project_backup_schedule_impact_environment_backup_status,
)
from ..models.project_backup_schedule_impact_environment_reason import (
    ProjectBackupScheduleImpactEnvironmentReason,
    check_project_backup_schedule_impact_environment_reason,
)
from ..models.project_backup_schedule_impact_environment_status import (
    ProjectBackupScheduleImpactEnvironmentStatus,
    check_project_backup_schedule_impact_environment_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.project_environment_backup_completion_forecast import ProjectEnvironmentBackupCompletionForecast
    from ..models.project_environment_backup_workload import ProjectEnvironmentBackupWorkload


T = TypeVar("T", bound="ProjectBackupScheduleImpactEnvironment")


@_attrs_define
class ProjectBackupScheduleImpactEnvironment:
    """The projected headroom of one environment for the reviewed start time."""

    environment: str
    environment_id: UUID
    workloads: list[ProjectEnvironmentBackupWorkload]
    policy_revision: int
    backup_status: ProjectBackupScheduleImpactEnvironmentBackupStatus
    status: ProjectBackupScheduleImpactEnvironmentStatus
    reason: ProjectBackupScheduleImpactEnvironmentReason
    fresh_until: datetime.datetime | Unset = UNSET
    start_seconds_before_expiry: float | Unset = UNSET
    completion_seconds_before_expiry: float | Unset = UNSET
    completion_forecast: ProjectEnvironmentBackupCompletionForecast | Unset = UNSET
    """The measured timing inputs and projected completion of the next verification."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        environment = self.environment

        environment_id = str(self.environment_id)

        workloads = []
        for workloads_item_data in self.workloads:
            workloads_item = workloads_item_data.to_dict()
            workloads.append(workloads_item)

        policy_revision = self.policy_revision

        backup_status: str = self.backup_status

        status: str = self.status

        reason: str = self.reason

        fresh_until: str | Unset = UNSET
        if not isinstance(self.fresh_until, Unset):
            fresh_until = self.fresh_until.isoformat()

        start_seconds_before_expiry = self.start_seconds_before_expiry

        completion_seconds_before_expiry = self.completion_seconds_before_expiry

        completion_forecast: dict[str, Any] | Unset = UNSET
        if not isinstance(self.completion_forecast, Unset):
            completion_forecast = self.completion_forecast.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "environment": environment,
                "environment_id": environment_id,
                "workloads": workloads,
                "policy_revision": policy_revision,
                "backup_status": backup_status,
                "status": status,
                "reason": reason,
            }
        )
        if fresh_until is not UNSET:
            field_dict["fresh_until"] = fresh_until
        if start_seconds_before_expiry is not UNSET:
            field_dict["start_seconds_before_expiry"] = start_seconds_before_expiry
        if completion_seconds_before_expiry is not UNSET:
            field_dict["completion_seconds_before_expiry"] = completion_seconds_before_expiry
        if completion_forecast is not UNSET:
            field_dict["completion_forecast"] = completion_forecast

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_environment_backup_completion_forecast import ProjectEnvironmentBackupCompletionForecast
        from ..models.project_environment_backup_workload import ProjectEnvironmentBackupWorkload

        d = dict(src_dict)
        environment = d.pop("environment")

        environment_id = UUID(d.pop("environment_id"))

        workloads = []
        _workloads = d.pop("workloads")
        for workloads_item_data in _workloads:
            workloads_item = ProjectEnvironmentBackupWorkload.from_dict(workloads_item_data)

            workloads.append(workloads_item)

        policy_revision = d.pop("policy_revision")

        backup_status = check_project_backup_schedule_impact_environment_backup_status(d.pop("backup_status"))

        status = check_project_backup_schedule_impact_environment_status(d.pop("status"))

        reason = check_project_backup_schedule_impact_environment_reason(d.pop("reason"))

        _fresh_until = d.pop("fresh_until", UNSET)
        fresh_until: datetime.datetime | Unset
        if isinstance(_fresh_until, Unset):
            fresh_until = UNSET
        else:
            fresh_until = datetime.datetime.fromisoformat(_fresh_until)

        start_seconds_before_expiry = d.pop("start_seconds_before_expiry", UNSET)

        completion_seconds_before_expiry = d.pop("completion_seconds_before_expiry", UNSET)

        _completion_forecast = d.pop("completion_forecast", UNSET)
        completion_forecast: ProjectEnvironmentBackupCompletionForecast | Unset
        if isinstance(_completion_forecast, Unset):
            completion_forecast = UNSET
        else:
            completion_forecast = ProjectEnvironmentBackupCompletionForecast.from_dict(_completion_forecast)

        project_backup_schedule_impact_environment = cls(
            environment=environment,
            environment_id=environment_id,
            workloads=workloads,
            policy_revision=policy_revision,
            backup_status=backup_status,
            status=status,
            reason=reason,
            fresh_until=fresh_until,
            start_seconds_before_expiry=start_seconds_before_expiry,
            completion_seconds_before_expiry=completion_seconds_before_expiry,
            completion_forecast=completion_forecast,
        )

        project_backup_schedule_impact_environment.additional_properties = d
        return project_backup_schedule_impact_environment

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
