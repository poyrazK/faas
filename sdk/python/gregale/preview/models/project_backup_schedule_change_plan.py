from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.project_backup_schedule_impact import ProjectBackupScheduleImpact


T = TypeVar("T", bound="ProjectBackupScheduleChangePlan")


@_attrs_define
class ProjectBackupScheduleChangePlan:
    """A saved proposal with its digest, current schedule and projected impact."""

    id: UUID
    expires_at: datetime.datetime
    current_daily_at_utc: str
    bucket_app_id: UUID
    bucket_id: UUID
    minimum_headroom_seconds: int
    impact: ProjectBackupScheduleImpact
    """The current and proposed delivery timing against protected environment deadlines."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        expires_at = self.expires_at.isoformat()

        current_daily_at_utc = self.current_daily_at_utc

        bucket_app_id = str(self.bucket_app_id)

        bucket_id = str(self.bucket_id)

        minimum_headroom_seconds = self.minimum_headroom_seconds

        impact = self.impact.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "expires_at": expires_at,
                "current_daily_at_utc": current_daily_at_utc,
                "bucket_app_id": bucket_app_id,
                "bucket_id": bucket_id,
                "minimum_headroom_seconds": minimum_headroom_seconds,
                "impact": impact,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_backup_schedule_impact import ProjectBackupScheduleImpact

        d = dict(src_dict)
        id = UUID(d.pop("id"))

        expires_at = datetime.datetime.fromisoformat(d.pop("expires_at"))

        current_daily_at_utc = d.pop("current_daily_at_utc")

        bucket_app_id = UUID(d.pop("bucket_app_id"))

        bucket_id = UUID(d.pop("bucket_id"))

        minimum_headroom_seconds = d.pop("minimum_headroom_seconds")

        impact = ProjectBackupScheduleImpact.from_dict(d.pop("impact"))

        project_backup_schedule_change_plan = cls(
            id=id,
            expires_at=expires_at,
            current_daily_at_utc=current_daily_at_utc,
            bucket_app_id=bucket_app_id,
            bucket_id=bucket_id,
            minimum_headroom_seconds=minimum_headroom_seconds,
            impact=impact,
        )

        project_backup_schedule_change_plan.additional_properties = d
        return project_backup_schedule_change_plan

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
