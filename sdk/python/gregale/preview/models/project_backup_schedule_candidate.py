from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_backup_schedule_candidate_status import (
    ProjectBackupScheduleCandidateStatus,
    check_project_backup_schedule_candidate_status,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="ProjectBackupScheduleCandidate")


@_attrs_define
class ProjectBackupScheduleCandidate:
    """A proposed UTC start and its estimated effect on the selected environments."""

    daily_at_utc: str
    proposed_next_run_at: datetime.datetime
    status: ProjectBackupScheduleCandidateStatus
    limiting_environment_id: UUID | Unset = UNSET
    minimum_completion_seconds_before_expiry: float | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        daily_at_utc = self.daily_at_utc

        proposed_next_run_at = self.proposed_next_run_at.isoformat()

        status: str = self.status

        limiting_environment_id: str | Unset = UNSET
        if not isinstance(self.limiting_environment_id, Unset):
            limiting_environment_id = str(self.limiting_environment_id)

        minimum_completion_seconds_before_expiry = self.minimum_completion_seconds_before_expiry

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "daily_at_utc": daily_at_utc,
                "proposed_next_run_at": proposed_next_run_at,
                "status": status,
            }
        )
        if limiting_environment_id is not UNSET:
            field_dict["limiting_environment_id"] = limiting_environment_id
        if minimum_completion_seconds_before_expiry is not UNSET:
            field_dict["minimum_completion_seconds_before_expiry"] = minimum_completion_seconds_before_expiry

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        daily_at_utc = d.pop("daily_at_utc")

        proposed_next_run_at = datetime.datetime.fromisoformat(d.pop("proposed_next_run_at"))

        status = check_project_backup_schedule_candidate_status(d.pop("status"))

        _limiting_environment_id = d.pop("limiting_environment_id", UNSET)
        limiting_environment_id: UUID | Unset
        if isinstance(_limiting_environment_id, Unset):
            limiting_environment_id = UNSET
        else:
            limiting_environment_id = UUID(_limiting_environment_id)

        minimum_completion_seconds_before_expiry = d.pop("minimum_completion_seconds_before_expiry", UNSET)

        project_backup_schedule_candidate = cls(
            daily_at_utc=daily_at_utc,
            proposed_next_run_at=proposed_next_run_at,
            status=status,
            limiting_environment_id=limiting_environment_id,
            minimum_completion_seconds_before_expiry=minimum_completion_seconds_before_expiry,
        )

        project_backup_schedule_candidate.additional_properties = d
        return project_backup_schedule_candidate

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
