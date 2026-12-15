from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_environment_backup_schedule_timing_code import (
    ProjectEnvironmentBackupScheduleTimingCode,
    check_project_environment_backup_schedule_timing_code,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.project_environment_backup_completion_forecast import ProjectEnvironmentBackupCompletionForecast
    from ..models.project_environment_backup_follow_up import ProjectEnvironmentBackupFollowUp


T = TypeVar("T", bound="ProjectEnvironmentBackupScheduleTiming")


@_attrs_define
class ProjectEnvironmentBackupScheduleTiming:
    """The schedule's projected position relative to the current verification deadline."""

    code: ProjectEnvironmentBackupScheduleTimingCode
    fresh_until: datetime.datetime | Unset = UNSET
    next_run_at: datetime.datetime | Unset = UNSET
    seconds_before_expiry: float | Unset = UNSET
    verify_after_delivery: bool | Unset = UNSET
    active_refresh_id: UUID | Unset = UNSET
    completion_forecast: ProjectEnvironmentBackupCompletionForecast | Unset = UNSET
    """The measured timing inputs and projected completion of the next verification."""
    follow_up: ProjectEnvironmentBackupFollowUp | Unset = UNSET
    """A follow-up command or tool grounded in the reviewed backup results."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        code: str = self.code

        fresh_until: str | Unset = UNSET
        if not isinstance(self.fresh_until, Unset):
            fresh_until = self.fresh_until.isoformat()

        next_run_at: str | Unset = UNSET
        if not isinstance(self.next_run_at, Unset):
            next_run_at = self.next_run_at.isoformat()

        seconds_before_expiry = self.seconds_before_expiry

        verify_after_delivery = self.verify_after_delivery

        active_refresh_id: str | Unset = UNSET
        if not isinstance(self.active_refresh_id, Unset):
            active_refresh_id = str(self.active_refresh_id)

        completion_forecast: dict[str, Any] | Unset = UNSET
        if not isinstance(self.completion_forecast, Unset):
            completion_forecast = self.completion_forecast.to_dict()

        follow_up: dict[str, Any] | Unset = UNSET
        if not isinstance(self.follow_up, Unset):
            follow_up = self.follow_up.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "code": code,
            }
        )
        if fresh_until is not UNSET:
            field_dict["fresh_until"] = fresh_until
        if next_run_at is not UNSET:
            field_dict["next_run_at"] = next_run_at
        if seconds_before_expiry is not UNSET:
            field_dict["seconds_before_expiry"] = seconds_before_expiry
        if verify_after_delivery is not UNSET:
            field_dict["verify_after_delivery"] = verify_after_delivery
        if active_refresh_id is not UNSET:
            field_dict["active_refresh_id"] = active_refresh_id
        if completion_forecast is not UNSET:
            field_dict["completion_forecast"] = completion_forecast
        if follow_up is not UNSET:
            field_dict["follow_up"] = follow_up

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_environment_backup_completion_forecast import ProjectEnvironmentBackupCompletionForecast
        from ..models.project_environment_backup_follow_up import ProjectEnvironmentBackupFollowUp

        d = dict(src_dict)
        code = check_project_environment_backup_schedule_timing_code(d.pop("code"))

        _fresh_until = d.pop("fresh_until", UNSET)
        fresh_until: datetime.datetime | Unset
        if isinstance(_fresh_until, Unset):
            fresh_until = UNSET
        else:
            fresh_until = datetime.datetime.fromisoformat(_fresh_until)

        _next_run_at = d.pop("next_run_at", UNSET)
        next_run_at: datetime.datetime | Unset
        if isinstance(_next_run_at, Unset):
            next_run_at = UNSET
        else:
            next_run_at = datetime.datetime.fromisoformat(_next_run_at)

        seconds_before_expiry = d.pop("seconds_before_expiry", UNSET)

        verify_after_delivery = d.pop("verify_after_delivery", UNSET)

        _active_refresh_id = d.pop("active_refresh_id", UNSET)
        active_refresh_id: UUID | Unset
        if isinstance(_active_refresh_id, Unset):
            active_refresh_id = UNSET
        else:
            active_refresh_id = UUID(_active_refresh_id)

        _completion_forecast = d.pop("completion_forecast", UNSET)
        completion_forecast: ProjectEnvironmentBackupCompletionForecast | Unset
        if isinstance(_completion_forecast, Unset):
            completion_forecast = UNSET
        else:
            completion_forecast = ProjectEnvironmentBackupCompletionForecast.from_dict(_completion_forecast)

        _follow_up = d.pop("follow_up", UNSET)
        follow_up: ProjectEnvironmentBackupFollowUp | Unset
        if isinstance(_follow_up, Unset):
            follow_up = UNSET
        else:
            follow_up = ProjectEnvironmentBackupFollowUp.from_dict(_follow_up)

        project_environment_backup_schedule_timing = cls(
            code=code,
            fresh_until=fresh_until,
            next_run_at=next_run_at,
            seconds_before_expiry=seconds_before_expiry,
            verify_after_delivery=verify_after_delivery,
            active_refresh_id=active_refresh_id,
            completion_forecast=completion_forecast,
            follow_up=follow_up,
        )

        project_environment_backup_schedule_timing.additional_properties = d
        return project_environment_backup_schedule_timing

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
