from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_environment_backup_schedule_preview_backup_status import (
    ProjectEnvironmentBackupSchedulePreviewBackupStatus,
    check_project_environment_backup_schedule_preview_backup_status,
)
from ..models.project_environment_backup_schedule_preview_forecast_basis import (
    ProjectEnvironmentBackupSchedulePreviewForecastBasis,
    check_project_environment_backup_schedule_preview_forecast_basis,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.project_environment_backup_completion_forecast import ProjectEnvironmentBackupCompletionForecast
    from ..models.project_environment_backup_workload import ProjectEnvironmentBackupWorkload


T = TypeVar("T", bound="ProjectEnvironmentBackupSchedulePreview")


@_attrs_define
class ProjectEnvironmentBackupSchedulePreview:
    """The completion estimate for a proposed backup start in one environment."""

    project: str
    project_id: UUID
    environment: str
    environment_id: UUID
    database_id: UUID
    database_name: str
    workloads: list[ProjectEnvironmentBackupWorkload]
    policy_revision: int
    evaluated_at: datetime.datetime
    backup_status: ProjectEnvironmentBackupSchedulePreviewBackupStatus
    daily_at_utc: str
    current_next_run_at: datetime.datetime
    proposed_next_run_at: datetime.datetime
    verify_after_delivery: bool
    forecast_basis: ProjectEnvironmentBackupSchedulePreviewForecastBasis
    fresh_until: datetime.datetime | Unset = UNSET
    """Deadline for the current verified archive"""
    start_seconds_before_expiry: float | Unset = UNSET
    """Signed time between the proposed start and the deadline. Zero places the start at expiry."""
    completion_seconds_before_expiry: float | Unset = UNSET
    """Signed time between the latest estimated completion and the deadline. Negative values indicate a possible
    shortfall."""
    completion_forecast: ProjectEnvironmentBackupCompletionForecast | Unset = UNSET
    """The measured timing inputs and projected completion of the next verification."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        project = self.project

        project_id = str(self.project_id)

        environment = self.environment

        environment_id = str(self.environment_id)

        database_id = str(self.database_id)

        database_name = self.database_name

        workloads = []
        for workloads_item_data in self.workloads:
            workloads_item = workloads_item_data.to_dict()
            workloads.append(workloads_item)

        policy_revision = self.policy_revision

        evaluated_at = self.evaluated_at.isoformat()

        backup_status: str = self.backup_status

        daily_at_utc = self.daily_at_utc

        current_next_run_at = self.current_next_run_at.isoformat()

        proposed_next_run_at = self.proposed_next_run_at.isoformat()

        verify_after_delivery = self.verify_after_delivery

        forecast_basis: str = self.forecast_basis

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
                "project": project,
                "project_id": project_id,
                "environment": environment,
                "environment_id": environment_id,
                "database_id": database_id,
                "database_name": database_name,
                "workloads": workloads,
                "policy_revision": policy_revision,
                "evaluated_at": evaluated_at,
                "backup_status": backup_status,
                "daily_at_utc": daily_at_utc,
                "current_next_run_at": current_next_run_at,
                "proposed_next_run_at": proposed_next_run_at,
                "verify_after_delivery": verify_after_delivery,
                "forecast_basis": forecast_basis,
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
        project = d.pop("project")

        project_id = UUID(d.pop("project_id"))

        environment = d.pop("environment")

        environment_id = UUID(d.pop("environment_id"))

        database_id = UUID(d.pop("database_id"))

        database_name = d.pop("database_name")

        workloads = []
        _workloads = d.pop("workloads")
        for workloads_item_data in _workloads:
            workloads_item = ProjectEnvironmentBackupWorkload.from_dict(workloads_item_data)

            workloads.append(workloads_item)

        policy_revision = d.pop("policy_revision")

        evaluated_at = datetime.datetime.fromisoformat(d.pop("evaluated_at"))

        backup_status = check_project_environment_backup_schedule_preview_backup_status(d.pop("backup_status"))

        daily_at_utc = d.pop("daily_at_utc")

        current_next_run_at = datetime.datetime.fromisoformat(d.pop("current_next_run_at"))

        proposed_next_run_at = datetime.datetime.fromisoformat(d.pop("proposed_next_run_at"))

        verify_after_delivery = d.pop("verify_after_delivery")

        forecast_basis = check_project_environment_backup_schedule_preview_forecast_basis(d.pop("forecast_basis"))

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

        project_environment_backup_schedule_preview = cls(
            project=project,
            project_id=project_id,
            environment=environment,
            environment_id=environment_id,
            database_id=database_id,
            database_name=database_name,
            workloads=workloads,
            policy_revision=policy_revision,
            evaluated_at=evaluated_at,
            backup_status=backup_status,
            daily_at_utc=daily_at_utc,
            current_next_run_at=current_next_run_at,
            proposed_next_run_at=proposed_next_run_at,
            verify_after_delivery=verify_after_delivery,
            forecast_basis=forecast_basis,
            fresh_until=fresh_until,
            start_seconds_before_expiry=start_seconds_before_expiry,
            completion_seconds_before_expiry=completion_seconds_before_expiry,
            completion_forecast=completion_forecast,
        )

        project_environment_backup_schedule_preview.additional_properties = d
        return project_environment_backup_schedule_preview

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
