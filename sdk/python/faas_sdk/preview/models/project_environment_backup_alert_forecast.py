from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.project_environment_backup_completion_forecast import ProjectEnvironmentBackupCompletionForecast


T = TypeVar("T", bound="ProjectEnvironmentBackupAlertForecast")


@_attrs_define
class ProjectEnvironmentBackupAlertForecast:
    """A completion estimate for a specific database delivery shown with an alert."""

    database_id: UUID
    database_name: str
    fresh_until: datetime.datetime
    next_run_at: datetime.datetime
    verify_after_delivery: bool
    forecast: ProjectEnvironmentBackupCompletionForecast
    """The measured timing inputs and projected completion of the next verification."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        database_id = str(self.database_id)

        database_name = self.database_name

        fresh_until = self.fresh_until.isoformat()

        next_run_at = self.next_run_at.isoformat()

        verify_after_delivery = self.verify_after_delivery

        forecast = self.forecast.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "database_id": database_id,
                "database_name": database_name,
                "fresh_until": fresh_until,
                "next_run_at": next_run_at,
                "verify_after_delivery": verify_after_delivery,
                "forecast": forecast,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_environment_backup_completion_forecast import ProjectEnvironmentBackupCompletionForecast

        d = dict(src_dict)
        database_id = UUID(d.pop("database_id"))

        database_name = d.pop("database_name")

        fresh_until = datetime.datetime.fromisoformat(d.pop("fresh_until"))

        next_run_at = datetime.datetime.fromisoformat(d.pop("next_run_at"))

        verify_after_delivery = d.pop("verify_after_delivery")

        forecast = ProjectEnvironmentBackupCompletionForecast.from_dict(d.pop("forecast"))

        project_environment_backup_alert_forecast = cls(
            database_id=database_id,
            database_name=database_name,
            fresh_until=fresh_until,
            next_run_at=next_run_at,
            verify_after_delivery=verify_after_delivery,
            forecast=forecast,
        )

        project_environment_backup_alert_forecast.additional_properties = d
        return project_environment_backup_alert_forecast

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
