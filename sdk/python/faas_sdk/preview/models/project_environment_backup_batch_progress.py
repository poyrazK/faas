from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_environment_backup_batch_progress_active_phase import (
    ProjectEnvironmentBackupBatchProgressActivePhase,
    check_project_environment_backup_batch_progress_active_phase,
)
from ..models.project_environment_backup_batch_progress_estimate_status import (
    ProjectEnvironmentBackupBatchProgressEstimateStatus,
    check_project_environment_backup_batch_progress_estimate_status,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="ProjectEnvironmentBackupBatchProgress")


@_attrs_define
class ProjectEnvironmentBackupBatchProgress:
    """Aggregate deliverability and verification progress for the saved batch."""

    evaluated_at: datetime.datetime
    total_databases: int
    verified_databases: int
    estimate_status: ProjectEnvironmentBackupBatchProgressEstimateStatus
    satisfied_databases: int | Unset = UNSET
    active_database_id: UUID | Unset = UNSET
    active_phase: ProjectEnvironmentBackupBatchProgressActivePhase | Unset = UNSET
    earliest_reviewed_expiry: datetime.datetime | Unset = UNSET
    """Earliest expiry recorded in the reviewed at-risk plan."""
    estimate_reason: str | Unset = UNSET
    """Reason the remaining work could not be estimated."""
    remaining_min_seconds: int | Unset = UNSET
    """Lower estimate for remaining work at evaluated_at."""
    remaining_max_seconds: int | Unset = UNSET
    """Upper estimate for remaining work at evaluated_at."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        evaluated_at = self.evaluated_at.isoformat()

        total_databases = self.total_databases

        verified_databases = self.verified_databases

        estimate_status: str = self.estimate_status

        satisfied_databases = self.satisfied_databases

        active_database_id: str | Unset = UNSET
        if not isinstance(self.active_database_id, Unset):
            active_database_id = str(self.active_database_id)

        active_phase: str | Unset = UNSET
        if not isinstance(self.active_phase, Unset):
            active_phase = self.active_phase

        earliest_reviewed_expiry: str | Unset = UNSET
        if not isinstance(self.earliest_reviewed_expiry, Unset):
            earliest_reviewed_expiry = self.earliest_reviewed_expiry.isoformat()

        estimate_reason = self.estimate_reason

        remaining_min_seconds = self.remaining_min_seconds

        remaining_max_seconds = self.remaining_max_seconds

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "evaluated_at": evaluated_at,
                "total_databases": total_databases,
                "verified_databases": verified_databases,
                "estimate_status": estimate_status,
            }
        )
        if satisfied_databases is not UNSET:
            field_dict["satisfied_databases"] = satisfied_databases
        if active_database_id is not UNSET:
            field_dict["active_database_id"] = active_database_id
        if active_phase is not UNSET:
            field_dict["active_phase"] = active_phase
        if earliest_reviewed_expiry is not UNSET:
            field_dict["earliest_reviewed_expiry"] = earliest_reviewed_expiry
        if estimate_reason is not UNSET:
            field_dict["estimate_reason"] = estimate_reason
        if remaining_min_seconds is not UNSET:
            field_dict["remaining_min_seconds"] = remaining_min_seconds
        if remaining_max_seconds is not UNSET:
            field_dict["remaining_max_seconds"] = remaining_max_seconds

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        evaluated_at = datetime.datetime.fromisoformat(d.pop("evaluated_at"))

        total_databases = d.pop("total_databases")

        verified_databases = d.pop("verified_databases")

        estimate_status = check_project_environment_backup_batch_progress_estimate_status(d.pop("estimate_status"))

        satisfied_databases = d.pop("satisfied_databases", UNSET)

        _active_database_id = d.pop("active_database_id", UNSET)
        active_database_id: UUID | Unset
        if isinstance(_active_database_id, Unset):
            active_database_id = UNSET
        else:
            active_database_id = UUID(_active_database_id)

        _active_phase = d.pop("active_phase", UNSET)
        active_phase: ProjectEnvironmentBackupBatchProgressActivePhase | Unset
        if isinstance(_active_phase, Unset):
            active_phase = UNSET
        else:
            active_phase = check_project_environment_backup_batch_progress_active_phase(_active_phase)

        _earliest_reviewed_expiry = d.pop("earliest_reviewed_expiry", UNSET)
        earliest_reviewed_expiry: datetime.datetime | Unset
        if isinstance(_earliest_reviewed_expiry, Unset):
            earliest_reviewed_expiry = UNSET
        else:
            earliest_reviewed_expiry = datetime.datetime.fromisoformat(_earliest_reviewed_expiry)

        estimate_reason = d.pop("estimate_reason", UNSET)

        remaining_min_seconds = d.pop("remaining_min_seconds", UNSET)

        remaining_max_seconds = d.pop("remaining_max_seconds", UNSET)

        project_environment_backup_batch_progress = cls(
            evaluated_at=evaluated_at,
            total_databases=total_databases,
            verified_databases=verified_databases,
            estimate_status=estimate_status,
            satisfied_databases=satisfied_databases,
            active_database_id=active_database_id,
            active_phase=active_phase,
            earliest_reviewed_expiry=earliest_reviewed_expiry,
            estimate_reason=estimate_reason,
            remaining_min_seconds=remaining_min_seconds,
            remaining_max_seconds=remaining_max_seconds,
        )

        project_environment_backup_batch_progress.additional_properties = d
        return project_environment_backup_batch_progress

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
