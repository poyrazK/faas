from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_backup_schedule_impact_forecast_basis import (
    ProjectBackupScheduleImpactForecastBasis,
    check_project_backup_schedule_impact_forecast_basis,
)
from ..models.project_backup_schedule_impact_scope import (
    ProjectBackupScheduleImpactScope,
    check_project_backup_schedule_impact_scope,
)
from ..models.project_backup_schedule_impact_status import (
    ProjectBackupScheduleImpactStatus,
    check_project_backup_schedule_impact_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.project_backup_schedule_impact_environment import ProjectBackupScheduleImpactEnvironment


T = TypeVar("T", bound="ProjectBackupScheduleImpact")


@_attrs_define
class ProjectBackupScheduleImpact:
    """The current and proposed delivery timing against protected environment deadlines."""

    project: str
    project_id: UUID
    database_id: UUID
    database_name: str
    evaluated_at: datetime.datetime
    daily_at_utc: str
    current_next_run_at: datetime.datetime
    proposed_next_run_at: datetime.datetime
    verify_after_delivery: bool
    forecast_basis: ProjectBackupScheduleImpactForecastBasis
    scope: ProjectBackupScheduleImpactScope
    coverage_complete: bool
    """Whether every protected environment in the selected scope was successfully evaluated."""
    evaluated_environment_count: int
    """Number of protected environments evaluated, including those without a binding to the selected database."""
    status: ProjectBackupScheduleImpactStatus
    environments: list[ProjectBackupScheduleImpactEnvironment]
    limiting_environment_id: UUID | Unset = UNSET
    """Environment with the smallest known completion headroom."""
    minimum_completion_seconds_before_expiry: float | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        project = self.project

        project_id = str(self.project_id)

        database_id = str(self.database_id)

        database_name = self.database_name

        evaluated_at = self.evaluated_at.isoformat()

        daily_at_utc = self.daily_at_utc

        current_next_run_at = self.current_next_run_at.isoformat()

        proposed_next_run_at = self.proposed_next_run_at.isoformat()

        verify_after_delivery = self.verify_after_delivery

        forecast_basis: str = self.forecast_basis

        scope: str = self.scope

        coverage_complete = self.coverage_complete

        evaluated_environment_count = self.evaluated_environment_count

        status: str = self.status

        environments = []
        for environments_item_data in self.environments:
            environments_item = environments_item_data.to_dict()
            environments.append(environments_item)

        limiting_environment_id: str | Unset = UNSET
        if not isinstance(self.limiting_environment_id, Unset):
            limiting_environment_id = str(self.limiting_environment_id)

        minimum_completion_seconds_before_expiry = self.minimum_completion_seconds_before_expiry

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "project": project,
                "project_id": project_id,
                "database_id": database_id,
                "database_name": database_name,
                "evaluated_at": evaluated_at,
                "daily_at_utc": daily_at_utc,
                "current_next_run_at": current_next_run_at,
                "proposed_next_run_at": proposed_next_run_at,
                "verify_after_delivery": verify_after_delivery,
                "forecast_basis": forecast_basis,
                "scope": scope,
                "coverage_complete": coverage_complete,
                "evaluated_environment_count": evaluated_environment_count,
                "status": status,
                "environments": environments,
            }
        )
        if limiting_environment_id is not UNSET:
            field_dict["limiting_environment_id"] = limiting_environment_id
        if minimum_completion_seconds_before_expiry is not UNSET:
            field_dict["minimum_completion_seconds_before_expiry"] = minimum_completion_seconds_before_expiry

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_backup_schedule_impact_environment import ProjectBackupScheduleImpactEnvironment

        d = dict(src_dict)
        project = d.pop("project")

        project_id = UUID(d.pop("project_id"))

        database_id = UUID(d.pop("database_id"))

        database_name = d.pop("database_name")

        evaluated_at = datetime.datetime.fromisoformat(d.pop("evaluated_at"))

        daily_at_utc = d.pop("daily_at_utc")

        current_next_run_at = datetime.datetime.fromisoformat(d.pop("current_next_run_at"))

        proposed_next_run_at = datetime.datetime.fromisoformat(d.pop("proposed_next_run_at"))

        verify_after_delivery = d.pop("verify_after_delivery")

        forecast_basis = check_project_backup_schedule_impact_forecast_basis(d.pop("forecast_basis"))

        scope = check_project_backup_schedule_impact_scope(d.pop("scope"))

        coverage_complete = d.pop("coverage_complete")

        evaluated_environment_count = d.pop("evaluated_environment_count")

        status = check_project_backup_schedule_impact_status(d.pop("status"))

        environments = []
        _environments = d.pop("environments")
        for environments_item_data in _environments:
            environments_item = ProjectBackupScheduleImpactEnvironment.from_dict(environments_item_data)

            environments.append(environments_item)

        _limiting_environment_id = d.pop("limiting_environment_id", UNSET)
        limiting_environment_id: UUID | Unset
        if isinstance(_limiting_environment_id, Unset):
            limiting_environment_id = UNSET
        else:
            limiting_environment_id = UUID(_limiting_environment_id)

        minimum_completion_seconds_before_expiry = d.pop("minimum_completion_seconds_before_expiry", UNSET)

        project_backup_schedule_impact = cls(
            project=project,
            project_id=project_id,
            database_id=database_id,
            database_name=database_name,
            evaluated_at=evaluated_at,
            daily_at_utc=daily_at_utc,
            current_next_run_at=current_next_run_at,
            proposed_next_run_at=proposed_next_run_at,
            verify_after_delivery=verify_after_delivery,
            forecast_basis=forecast_basis,
            scope=scope,
            coverage_complete=coverage_complete,
            evaluated_environment_count=evaluated_environment_count,
            status=status,
            environments=environments,
            limiting_environment_id=limiting_environment_id,
            minimum_completion_seconds_before_expiry=minimum_completion_seconds_before_expiry,
        )

        project_backup_schedule_impact.additional_properties = d
        return project_backup_schedule_impact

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
