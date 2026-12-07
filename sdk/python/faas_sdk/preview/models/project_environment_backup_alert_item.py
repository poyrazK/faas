from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_environment_backup_alert_item_status import (
    ProjectEnvironmentBackupAlertItemStatus,
    check_project_environment_backup_alert_item_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.project_environment_backup_alert_action import ProjectEnvironmentBackupAlertAction
    from ..models.project_environment_backup_alert_forecast import ProjectEnvironmentBackupAlertForecast
    from ..models.project_environment_backup_workload import ProjectEnvironmentBackupWorkload


T = TypeVar("T", bound="ProjectEnvironmentBackupAlertItem")


@_attrs_define
class ProjectEnvironmentBackupAlertItem:
    """An environment alert with affected workloads and suggested follow-up."""

    project: str
    project_id: UUID
    environment: str
    environment_id: UUID
    status: ProjectEnvironmentBackupAlertItemStatus
    fresh_until: datetime.datetime
    """Earliest backup freshness deadline in the alert."""
    evaluated_at: datetime.datetime
    workloads: list[ProjectEnvironmentBackupWorkload]
    follow_up: ProjectEnvironmentBackupAlertAction
    """A command or MCP call for investigating an environment backup alert."""
    completion_forecasts: list[ProjectEnvironmentBackupAlertForecast] | Unset = UNSET
    """Scheduled completion forecasts for passing backups in the warning window."""
    backup_check_follow_up: ProjectEnvironmentBackupAlertAction | Unset = UNSET
    """A command or MCP call for investigating an environment backup alert."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        project = self.project

        project_id = str(self.project_id)

        environment = self.environment

        environment_id = str(self.environment_id)

        status: str = self.status

        fresh_until = self.fresh_until.isoformat()

        evaluated_at = self.evaluated_at.isoformat()

        workloads = []
        for workloads_item_data in self.workloads:
            workloads_item = workloads_item_data.to_dict()
            workloads.append(workloads_item)

        follow_up = self.follow_up.to_dict()

        completion_forecasts: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.completion_forecasts, Unset):
            completion_forecasts = []
            for completion_forecasts_item_data in self.completion_forecasts:
                completion_forecasts_item = completion_forecasts_item_data.to_dict()
                completion_forecasts.append(completion_forecasts_item)

        backup_check_follow_up: dict[str, Any] | Unset = UNSET
        if not isinstance(self.backup_check_follow_up, Unset):
            backup_check_follow_up = self.backup_check_follow_up.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "project": project,
                "project_id": project_id,
                "environment": environment,
                "environment_id": environment_id,
                "status": status,
                "fresh_until": fresh_until,
                "evaluated_at": evaluated_at,
                "workloads": workloads,
                "follow_up": follow_up,
            }
        )
        if completion_forecasts is not UNSET:
            field_dict["completion_forecasts"] = completion_forecasts
        if backup_check_follow_up is not UNSET:
            field_dict["backup_check_follow_up"] = backup_check_follow_up

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_environment_backup_alert_action import ProjectEnvironmentBackupAlertAction
        from ..models.project_environment_backup_alert_forecast import ProjectEnvironmentBackupAlertForecast
        from ..models.project_environment_backup_workload import ProjectEnvironmentBackupWorkload

        d = dict(src_dict)
        project = d.pop("project")

        project_id = UUID(d.pop("project_id"))

        environment = d.pop("environment")

        environment_id = UUID(d.pop("environment_id"))

        status = check_project_environment_backup_alert_item_status(d.pop("status"))

        fresh_until = datetime.datetime.fromisoformat(d.pop("fresh_until"))

        evaluated_at = datetime.datetime.fromisoformat(d.pop("evaluated_at"))

        workloads = []
        _workloads = d.pop("workloads")
        for workloads_item_data in _workloads:
            workloads_item = ProjectEnvironmentBackupWorkload.from_dict(workloads_item_data)

            workloads.append(workloads_item)

        follow_up = ProjectEnvironmentBackupAlertAction.from_dict(d.pop("follow_up"))

        _completion_forecasts = d.pop("completion_forecasts", UNSET)
        completion_forecasts: list[ProjectEnvironmentBackupAlertForecast] | Unset = UNSET
        if _completion_forecasts is not UNSET:
            completion_forecasts = []
            for completion_forecasts_item_data in _completion_forecasts:
                completion_forecasts_item = ProjectEnvironmentBackupAlertForecast.from_dict(
                    completion_forecasts_item_data
                )

                completion_forecasts.append(completion_forecasts_item)

        _backup_check_follow_up = d.pop("backup_check_follow_up", UNSET)
        backup_check_follow_up: ProjectEnvironmentBackupAlertAction | Unset
        if isinstance(_backup_check_follow_up, Unset):
            backup_check_follow_up = UNSET
        else:
            backup_check_follow_up = ProjectEnvironmentBackupAlertAction.from_dict(_backup_check_follow_up)

        project_environment_backup_alert_item = cls(
            project=project,
            project_id=project_id,
            environment=environment,
            environment_id=environment_id,
            status=status,
            fresh_until=fresh_until,
            evaluated_at=evaluated_at,
            workloads=workloads,
            follow_up=follow_up,
            completion_forecasts=completion_forecasts,
            backup_check_follow_up=backup_check_follow_up,
        )

        project_environment_backup_alert_item.additional_properties = d
        return project_environment_backup_alert_item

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
