from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_environment_backup_coverage_item_status import (
    ProjectEnvironmentBackupCoverageItemStatus,
    check_project_environment_backup_coverage_item_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.project_environment_backup_coverage_action import ProjectEnvironmentBackupCoverageAction
    from ..models.project_environment_backup_workload import ProjectEnvironmentBackupWorkload


T = TypeVar("T", bound="ProjectEnvironmentBackupCoverageItem")


@_attrs_define
class ProjectEnvironmentBackupCoverageItem:
    """Backup coverage and the affected workloads for one environment."""

    project: str
    project_id: UUID
    environment: str
    environment_id: UUID
    policy_revision: int
    status: ProjectEnvironmentBackupCoverageItemStatus
    reason: str
    """Stable reason code for the row's status."""
    workloads: list[ProjectEnvironmentBackupWorkload]
    follow_up: ProjectEnvironmentBackupCoverageAction
    """A read-only command or tool for examining an environment's backup coverage."""
    last_attempted_at: datetime.datetime | Unset = UNSET
    last_successful_check_at: datetime.datetime | Unset = UNSET
    """Last completed evidence read for this policy and warning window."""
    next_check_at: datetime.datetime | Unset = UNSET
    fresh_until: datetime.datetime | Unset = UNSET
    """Earliest known freshness deadline in the checked evidence."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        project = self.project

        project_id = str(self.project_id)

        environment = self.environment

        environment_id = str(self.environment_id)

        policy_revision = self.policy_revision

        status: str = self.status

        reason = self.reason

        workloads = []
        for workloads_item_data in self.workloads:
            workloads_item = workloads_item_data.to_dict()
            workloads.append(workloads_item)

        follow_up = self.follow_up.to_dict()

        last_attempted_at: str | Unset = UNSET
        if not isinstance(self.last_attempted_at, Unset):
            last_attempted_at = self.last_attempted_at.isoformat()

        last_successful_check_at: str | Unset = UNSET
        if not isinstance(self.last_successful_check_at, Unset):
            last_successful_check_at = self.last_successful_check_at.isoformat()

        next_check_at: str | Unset = UNSET
        if not isinstance(self.next_check_at, Unset):
            next_check_at = self.next_check_at.isoformat()

        fresh_until: str | Unset = UNSET
        if not isinstance(self.fresh_until, Unset):
            fresh_until = self.fresh_until.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "project": project,
                "project_id": project_id,
                "environment": environment,
                "environment_id": environment_id,
                "policy_revision": policy_revision,
                "status": status,
                "reason": reason,
                "workloads": workloads,
                "follow_up": follow_up,
            }
        )
        if last_attempted_at is not UNSET:
            field_dict["last_attempted_at"] = last_attempted_at
        if last_successful_check_at is not UNSET:
            field_dict["last_successful_check_at"] = last_successful_check_at
        if next_check_at is not UNSET:
            field_dict["next_check_at"] = next_check_at
        if fresh_until is not UNSET:
            field_dict["fresh_until"] = fresh_until

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_environment_backup_coverage_action import ProjectEnvironmentBackupCoverageAction
        from ..models.project_environment_backup_workload import ProjectEnvironmentBackupWorkload

        d = dict(src_dict)
        project = d.pop("project")

        project_id = UUID(d.pop("project_id"))

        environment = d.pop("environment")

        environment_id = UUID(d.pop("environment_id"))

        policy_revision = d.pop("policy_revision")

        status = check_project_environment_backup_coverage_item_status(d.pop("status"))

        reason = d.pop("reason")

        workloads = []
        _workloads = d.pop("workloads")
        for workloads_item_data in _workloads:
            workloads_item = ProjectEnvironmentBackupWorkload.from_dict(workloads_item_data)

            workloads.append(workloads_item)

        follow_up = ProjectEnvironmentBackupCoverageAction.from_dict(d.pop("follow_up"))

        _last_attempted_at = d.pop("last_attempted_at", UNSET)
        last_attempted_at: datetime.datetime | Unset
        if isinstance(_last_attempted_at, Unset):
            last_attempted_at = UNSET
        else:
            last_attempted_at = datetime.datetime.fromisoformat(_last_attempted_at)

        _last_successful_check_at = d.pop("last_successful_check_at", UNSET)
        last_successful_check_at: datetime.datetime | Unset
        if isinstance(_last_successful_check_at, Unset):
            last_successful_check_at = UNSET
        else:
            last_successful_check_at = datetime.datetime.fromisoformat(_last_successful_check_at)

        _next_check_at = d.pop("next_check_at", UNSET)
        next_check_at: datetime.datetime | Unset
        if isinstance(_next_check_at, Unset):
            next_check_at = UNSET
        else:
            next_check_at = datetime.datetime.fromisoformat(_next_check_at)

        _fresh_until = d.pop("fresh_until", UNSET)
        fresh_until: datetime.datetime | Unset
        if isinstance(_fresh_until, Unset):
            fresh_until = UNSET
        else:
            fresh_until = datetime.datetime.fromisoformat(_fresh_until)

        project_environment_backup_coverage_item = cls(
            project=project,
            project_id=project_id,
            environment=environment,
            environment_id=environment_id,
            policy_revision=policy_revision,
            status=status,
            reason=reason,
            workloads=workloads,
            follow_up=follow_up,
            last_attempted_at=last_attempted_at,
            last_successful_check_at=last_successful_check_at,
            next_check_at=next_check_at,
            fresh_until=fresh_until,
        )

        project_environment_backup_coverage_item.additional_properties = d
        return project_environment_backup_coverage_item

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
