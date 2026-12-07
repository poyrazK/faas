from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_environment_backup_check_response_max_age_source import (
    ProjectEnvironmentBackupCheckResponseMaxAgeSource,
    check_project_environment_backup_check_response_max_age_source,
)
from ..models.project_environment_backup_check_response_status import (
    ProjectEnvironmentBackupCheckResponseStatus,
    check_project_environment_backup_check_response_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.project_environment_backup_alert import ProjectEnvironmentBackupAlert
    from ..models.project_environment_backup_batch_follow_up import ProjectEnvironmentBackupBatchFollowUp
    from ..models.project_environment_backup_database import ProjectEnvironmentBackupDatabase
    from ..models.project_environment_backup_next_step import ProjectEnvironmentBackupNextStep
    from ..models.project_environment_backup_workload import ProjectEnvironmentBackupWorkload
    from ..models.project_promotion_backup_policy import ProjectPromotionBackupPolicy


T = TypeVar("T", bound="ProjectEnvironmentBackupCheckResponse")


@_attrs_define
class ProjectEnvironmentBackupCheckResponse:
    """Backup evidence and policy verdicts for an environment's live PostgreSQL bindings."""

    project_slug: str
    project_id: UUID
    environment: str
    environment_id: UUID
    evaluated_at: datetime.datetime
    inventory_complete: bool
    status: ProjectEnvironmentBackupCheckResponseStatus
    code: str
    max_age_seconds: float
    max_age_source: ProjectEnvironmentBackupCheckResponseMaxAgeSource
    workloads: list[ProjectEnvironmentBackupWorkload]
    """Destination workload identities accounted for in the snapshot."""
    databases: list[ProjectEnvironmentBackupDatabase]
    fresh_until: datetime.datetime | Unset = UNSET
    seconds_remaining: float | Unset = UNSET
    first_expiring_database_id: UUID | Unset = UNSET
    next_steps: list[ProjectEnvironmentBackupNextStep] | Unset = UNSET
    active_alert: ProjectEnvironmentBackupAlert | Unset = UNSET
    """The current policy or timing concern for an environment's portable backups."""
    batch_follow_up: ProjectEnvironmentBackupBatchFollowUp | Unset = UNSET
    """A scoped action to recheck backup freshness after the batch finishes."""
    proactive_batch_follow_up: ProjectEnvironmentBackupBatchFollowUp | Unset = UNSET
    """A scoped action to recheck backup freshness after the batch finishes."""
    policy: ProjectPromotionBackupPolicy | Unset = UNSET
    """An environment's revisioned portable backup requirement for new promotion admissions."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        project_slug = self.project_slug

        project_id = str(self.project_id)

        environment = self.environment

        environment_id = str(self.environment_id)

        evaluated_at = self.evaluated_at.isoformat()

        inventory_complete = self.inventory_complete

        status: str = self.status

        code = self.code

        max_age_seconds = self.max_age_seconds

        max_age_source: str = self.max_age_source

        workloads = []
        for workloads_item_data in self.workloads:
            workloads_item = workloads_item_data.to_dict()
            workloads.append(workloads_item)

        databases = []
        for databases_item_data in self.databases:
            databases_item = databases_item_data.to_dict()
            databases.append(databases_item)

        fresh_until: str | Unset = UNSET
        if not isinstance(self.fresh_until, Unset):
            fresh_until = self.fresh_until.isoformat()

        seconds_remaining = self.seconds_remaining

        first_expiring_database_id: str | Unset = UNSET
        if not isinstance(self.first_expiring_database_id, Unset):
            first_expiring_database_id = str(self.first_expiring_database_id)

        next_steps: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.next_steps, Unset):
            next_steps = []
            for next_steps_item_data in self.next_steps:
                next_steps_item = next_steps_item_data.to_dict()
                next_steps.append(next_steps_item)

        active_alert: dict[str, Any] | Unset = UNSET
        if not isinstance(self.active_alert, Unset):
            active_alert = self.active_alert.to_dict()

        batch_follow_up: dict[str, Any] | Unset = UNSET
        if not isinstance(self.batch_follow_up, Unset):
            batch_follow_up = self.batch_follow_up.to_dict()

        proactive_batch_follow_up: dict[str, Any] | Unset = UNSET
        if not isinstance(self.proactive_batch_follow_up, Unset):
            proactive_batch_follow_up = self.proactive_batch_follow_up.to_dict()

        policy: dict[str, Any] | Unset = UNSET
        if not isinstance(self.policy, Unset):
            policy = self.policy.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "project_slug": project_slug,
                "project_id": project_id,
                "environment": environment,
                "environment_id": environment_id,
                "evaluated_at": evaluated_at,
                "inventory_complete": inventory_complete,
                "status": status,
                "code": code,
                "max_age_seconds": max_age_seconds,
                "max_age_source": max_age_source,
                "workloads": workloads,
                "databases": databases,
            }
        )
        if fresh_until is not UNSET:
            field_dict["fresh_until"] = fresh_until
        if seconds_remaining is not UNSET:
            field_dict["seconds_remaining"] = seconds_remaining
        if first_expiring_database_id is not UNSET:
            field_dict["first_expiring_database_id"] = first_expiring_database_id
        if next_steps is not UNSET:
            field_dict["next_steps"] = next_steps
        if active_alert is not UNSET:
            field_dict["active_alert"] = active_alert
        if batch_follow_up is not UNSET:
            field_dict["batch_follow_up"] = batch_follow_up
        if proactive_batch_follow_up is not UNSET:
            field_dict["proactive_batch_follow_up"] = proactive_batch_follow_up
        if policy is not UNSET:
            field_dict["policy"] = policy

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_environment_backup_alert import ProjectEnvironmentBackupAlert
        from ..models.project_environment_backup_batch_follow_up import ProjectEnvironmentBackupBatchFollowUp
        from ..models.project_environment_backup_database import ProjectEnvironmentBackupDatabase
        from ..models.project_environment_backup_next_step import ProjectEnvironmentBackupNextStep
        from ..models.project_environment_backup_workload import ProjectEnvironmentBackupWorkload
        from ..models.project_promotion_backup_policy import ProjectPromotionBackupPolicy

        d = dict(src_dict)
        project_slug = d.pop("project_slug")

        project_id = UUID(d.pop("project_id"))

        environment = d.pop("environment")

        environment_id = UUID(d.pop("environment_id"))

        evaluated_at = datetime.datetime.fromisoformat(d.pop("evaluated_at"))

        inventory_complete = d.pop("inventory_complete")

        status = check_project_environment_backup_check_response_status(d.pop("status"))

        code = d.pop("code")

        max_age_seconds = d.pop("max_age_seconds")

        max_age_source = check_project_environment_backup_check_response_max_age_source(d.pop("max_age_source"))

        workloads = []
        _workloads = d.pop("workloads")
        for workloads_item_data in _workloads:
            workloads_item = ProjectEnvironmentBackupWorkload.from_dict(workloads_item_data)

            workloads.append(workloads_item)

        databases = []
        _databases = d.pop("databases")
        for databases_item_data in _databases:
            databases_item = ProjectEnvironmentBackupDatabase.from_dict(databases_item_data)

            databases.append(databases_item)

        _fresh_until = d.pop("fresh_until", UNSET)
        fresh_until: datetime.datetime | Unset
        if isinstance(_fresh_until, Unset):
            fresh_until = UNSET
        else:
            fresh_until = datetime.datetime.fromisoformat(_fresh_until)

        seconds_remaining = d.pop("seconds_remaining", UNSET)

        _first_expiring_database_id = d.pop("first_expiring_database_id", UNSET)
        first_expiring_database_id: UUID | Unset
        if isinstance(_first_expiring_database_id, Unset):
            first_expiring_database_id = UNSET
        else:
            first_expiring_database_id = UUID(_first_expiring_database_id)

        _next_steps = d.pop("next_steps", UNSET)
        next_steps: list[ProjectEnvironmentBackupNextStep] | Unset = UNSET
        if _next_steps is not UNSET:
            next_steps = []
            for next_steps_item_data in _next_steps:
                next_steps_item = ProjectEnvironmentBackupNextStep.from_dict(next_steps_item_data)

                next_steps.append(next_steps_item)

        _active_alert = d.pop("active_alert", UNSET)
        active_alert: ProjectEnvironmentBackupAlert | Unset
        if isinstance(_active_alert, Unset):
            active_alert = UNSET
        else:
            active_alert = ProjectEnvironmentBackupAlert.from_dict(_active_alert)

        _batch_follow_up = d.pop("batch_follow_up", UNSET)
        batch_follow_up: ProjectEnvironmentBackupBatchFollowUp | Unset
        if isinstance(_batch_follow_up, Unset):
            batch_follow_up = UNSET
        else:
            batch_follow_up = ProjectEnvironmentBackupBatchFollowUp.from_dict(_batch_follow_up)

        _proactive_batch_follow_up = d.pop("proactive_batch_follow_up", UNSET)
        proactive_batch_follow_up: ProjectEnvironmentBackupBatchFollowUp | Unset
        if isinstance(_proactive_batch_follow_up, Unset):
            proactive_batch_follow_up = UNSET
        else:
            proactive_batch_follow_up = ProjectEnvironmentBackupBatchFollowUp.from_dict(_proactive_batch_follow_up)

        _policy = d.pop("policy", UNSET)
        policy: ProjectPromotionBackupPolicy | Unset
        if isinstance(_policy, Unset):
            policy = UNSET
        else:
            policy = ProjectPromotionBackupPolicy.from_dict(_policy)

        project_environment_backup_check_response = cls(
            project_slug=project_slug,
            project_id=project_id,
            environment=environment,
            environment_id=environment_id,
            evaluated_at=evaluated_at,
            inventory_complete=inventory_complete,
            status=status,
            code=code,
            max_age_seconds=max_age_seconds,
            max_age_source=max_age_source,
            workloads=workloads,
            databases=databases,
            fresh_until=fresh_until,
            seconds_remaining=seconds_remaining,
            first_expiring_database_id=first_expiring_database_id,
            next_steps=next_steps,
            active_alert=active_alert,
            batch_follow_up=batch_follow_up,
            proactive_batch_follow_up=proactive_batch_follow_up,
            policy=policy,
        )

        project_environment_backup_check_response.additional_properties = d
        return project_environment_backup_check_response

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
