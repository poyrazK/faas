from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_environment_backup_completion_forecast_reason import (
    ProjectEnvironmentBackupCompletionForecastReason,
    check_project_environment_backup_completion_forecast_reason,
)
from ..models.project_environment_backup_completion_forecast_status import (
    ProjectEnvironmentBackupCompletionForecastStatus,
    check_project_environment_backup_completion_forecast_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.project_environment_backup_follow_up import ProjectEnvironmentBackupFollowUp


T = TypeVar("T", bound="ProjectEnvironmentBackupCompletionForecast")


@_attrs_define
class ProjectEnvironmentBackupCompletionForecast:
    """The measured timing inputs and projected completion of the next verification."""

    status: ProjectEnvironmentBackupCompletionForecastStatus
    reason: ProjectEnvironmentBackupCompletionForecastReason
    sample_count: int
    earliest_completion_at: datetime.datetime | Unset = UNSET
    latest_completion_at: datetime.datetime | Unset = UNSET
    follow_up: ProjectEnvironmentBackupFollowUp | Unset = UNSET
    """A follow-up command or tool grounded in the reviewed backup results."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        reason: str = self.reason

        sample_count = self.sample_count

        earliest_completion_at: str | Unset = UNSET
        if not isinstance(self.earliest_completion_at, Unset):
            earliest_completion_at = self.earliest_completion_at.isoformat()

        latest_completion_at: str | Unset = UNSET
        if not isinstance(self.latest_completion_at, Unset):
            latest_completion_at = self.latest_completion_at.isoformat()

        follow_up: dict[str, Any] | Unset = UNSET
        if not isinstance(self.follow_up, Unset):
            follow_up = self.follow_up.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "reason": reason,
                "sample_count": sample_count,
            }
        )
        if earliest_completion_at is not UNSET:
            field_dict["earliest_completion_at"] = earliest_completion_at
        if latest_completion_at is not UNSET:
            field_dict["latest_completion_at"] = latest_completion_at
        if follow_up is not UNSET:
            field_dict["follow_up"] = follow_up

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_environment_backup_follow_up import ProjectEnvironmentBackupFollowUp

        d = dict(src_dict)
        status = check_project_environment_backup_completion_forecast_status(d.pop("status"))

        reason = check_project_environment_backup_completion_forecast_reason(d.pop("reason"))

        sample_count = d.pop("sample_count")

        _earliest_completion_at = d.pop("earliest_completion_at", UNSET)
        earliest_completion_at: datetime.datetime | Unset
        if isinstance(_earliest_completion_at, Unset):
            earliest_completion_at = UNSET
        else:
            earliest_completion_at = datetime.datetime.fromisoformat(_earliest_completion_at)

        _latest_completion_at = d.pop("latest_completion_at", UNSET)
        latest_completion_at: datetime.datetime | Unset
        if isinstance(_latest_completion_at, Unset):
            latest_completion_at = UNSET
        else:
            latest_completion_at = datetime.datetime.fromisoformat(_latest_completion_at)

        _follow_up = d.pop("follow_up", UNSET)
        follow_up: ProjectEnvironmentBackupFollowUp | Unset
        if isinstance(_follow_up, Unset):
            follow_up = UNSET
        else:
            follow_up = ProjectEnvironmentBackupFollowUp.from_dict(_follow_up)

        project_environment_backup_completion_forecast = cls(
            status=status,
            reason=reason,
            sample_count=sample_count,
            earliest_completion_at=earliest_completion_at,
            latest_completion_at=latest_completion_at,
            follow_up=follow_up,
        )

        project_environment_backup_completion_forecast.additional_properties = d
        return project_environment_backup_completion_forecast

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
