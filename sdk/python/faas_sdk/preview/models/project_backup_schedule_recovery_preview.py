from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_backup_schedule_recovery_preview_reason_code import (
    ProjectBackupScheduleRecoveryPreviewReasonCode,
    check_project_backup_schedule_recovery_preview_reason_code,
)
from ..models.project_backup_schedule_recovery_preview_scope import (
    ProjectBackupScheduleRecoveryPreviewScope,
    check_project_backup_schedule_recovery_preview_scope,
)
from ..models.project_backup_schedule_recovery_preview_status import (
    ProjectBackupScheduleRecoveryPreviewStatus,
    check_project_backup_schedule_recovery_preview_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.managed_postgres_backup_refresh_plan import ManagedPostgresBackupRefreshPlan
    from ..models.project_backup_schedule_history_check import ProjectBackupScheduleHistoryCheck
    from ..models.project_backup_schedule_history_environment import ProjectBackupScheduleHistoryEnvironment
    from ..models.project_backup_schedule_recovery_approval import ProjectBackupScheduleRecoveryApproval


T = TypeVar("T", bound="ProjectBackupScheduleRecoveryPreview")


@_attrs_define
class ProjectBackupScheduleRecoveryPreview:
    """A preview of recovering a failed first delivery against the current schedule."""

    plan_id: UUID
    project: str
    project_id: UUID
    database: str
    database_id: UUID
    scope: ProjectBackupScheduleRecoveryPreviewScope
    environments: list[ProjectBackupScheduleHistoryEnvironment]
    first_run_status: str
    observed_at: datetime.datetime
    status: ProjectBackupScheduleRecoveryPreviewStatus
    reason_code: ProjectBackupScheduleRecoveryPreviewReasonCode
    first_run: ProjectBackupScheduleHistoryCheck
    """Exact read-only API path and CLI arguments to inspect the first backup for this plan."""
    reviewed_environment_ids: list[UUID] | Unset = UNSET
    schedule_revision: UUID | Unset = UNSET
    """Schedule revision pinned by the reviewed first run."""
    first_run_error_code: str | Unset = UNSET
    refresh_plan: ManagedPostgresBackupRefreshPlan | Unset = UNSET
    """A review of the schedule and destination that an on-demand backup would use."""
    approval: ProjectBackupScheduleRecoveryApproval | Unset = UNSET
    """The expected schedule and refresh identity required to apply a recovery preview."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        plan_id = str(self.plan_id)

        project = self.project

        project_id = str(self.project_id)

        database = self.database

        database_id = str(self.database_id)

        scope: str = self.scope

        environments = []
        for environments_item_data in self.environments:
            environments_item = environments_item_data.to_dict()
            environments.append(environments_item)

        first_run_status = self.first_run_status

        observed_at = self.observed_at.isoformat()

        status: str = self.status

        reason_code: str = self.reason_code

        first_run = self.first_run.to_dict()

        reviewed_environment_ids: list[str] | Unset = UNSET
        if not isinstance(self.reviewed_environment_ids, Unset):
            reviewed_environment_ids = []
            for reviewed_environment_ids_item_data in self.reviewed_environment_ids:
                reviewed_environment_ids_item = str(reviewed_environment_ids_item_data)
                reviewed_environment_ids.append(reviewed_environment_ids_item)

        schedule_revision: str | Unset = UNSET
        if not isinstance(self.schedule_revision, Unset):
            schedule_revision = str(self.schedule_revision)

        first_run_error_code = self.first_run_error_code

        refresh_plan: dict[str, Any] | Unset = UNSET
        if not isinstance(self.refresh_plan, Unset):
            refresh_plan = self.refresh_plan.to_dict()

        approval: dict[str, Any] | Unset = UNSET
        if not isinstance(self.approval, Unset):
            approval = self.approval.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "plan_id": plan_id,
                "project": project,
                "project_id": project_id,
                "database": database,
                "database_id": database_id,
                "scope": scope,
                "environments": environments,
                "first_run_status": first_run_status,
                "observed_at": observed_at,
                "status": status,
                "reason_code": reason_code,
                "first_run": first_run,
            }
        )
        if reviewed_environment_ids is not UNSET:
            field_dict["reviewed_environment_ids"] = reviewed_environment_ids
        if schedule_revision is not UNSET:
            field_dict["schedule_revision"] = schedule_revision
        if first_run_error_code is not UNSET:
            field_dict["first_run_error_code"] = first_run_error_code
        if refresh_plan is not UNSET:
            field_dict["refresh_plan"] = refresh_plan
        if approval is not UNSET:
            field_dict["approval"] = approval

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.managed_postgres_backup_refresh_plan import ManagedPostgresBackupRefreshPlan
        from ..models.project_backup_schedule_history_check import ProjectBackupScheduleHistoryCheck
        from ..models.project_backup_schedule_history_environment import ProjectBackupScheduleHistoryEnvironment
        from ..models.project_backup_schedule_recovery_approval import ProjectBackupScheduleRecoveryApproval

        d = dict(src_dict)
        plan_id = UUID(d.pop("plan_id"))

        project = d.pop("project")

        project_id = UUID(d.pop("project_id"))

        database = d.pop("database")

        database_id = UUID(d.pop("database_id"))

        scope = check_project_backup_schedule_recovery_preview_scope(d.pop("scope"))

        environments = []
        _environments = d.pop("environments")
        for environments_item_data in _environments:
            environments_item = ProjectBackupScheduleHistoryEnvironment.from_dict(environments_item_data)

            environments.append(environments_item)

        first_run_status = d.pop("first_run_status")

        observed_at = datetime.datetime.fromisoformat(d.pop("observed_at"))

        status = check_project_backup_schedule_recovery_preview_status(d.pop("status"))

        reason_code = check_project_backup_schedule_recovery_preview_reason_code(d.pop("reason_code"))

        first_run = ProjectBackupScheduleHistoryCheck.from_dict(d.pop("first_run"))

        _reviewed_environment_ids = d.pop("reviewed_environment_ids", UNSET)
        reviewed_environment_ids: list[UUID] | Unset = UNSET
        if _reviewed_environment_ids is not UNSET:
            reviewed_environment_ids = []
            for reviewed_environment_ids_item_data in _reviewed_environment_ids:
                reviewed_environment_ids_item = UUID(reviewed_environment_ids_item_data)

                reviewed_environment_ids.append(reviewed_environment_ids_item)

        _schedule_revision = d.pop("schedule_revision", UNSET)
        schedule_revision: UUID | Unset
        if isinstance(_schedule_revision, Unset):
            schedule_revision = UNSET
        else:
            schedule_revision = UUID(_schedule_revision)

        first_run_error_code = d.pop("first_run_error_code", UNSET)

        _refresh_plan = d.pop("refresh_plan", UNSET)
        refresh_plan: ManagedPostgresBackupRefreshPlan | Unset
        if isinstance(_refresh_plan, Unset):
            refresh_plan = UNSET
        else:
            refresh_plan = ManagedPostgresBackupRefreshPlan.from_dict(_refresh_plan)

        _approval = d.pop("approval", UNSET)
        approval: ProjectBackupScheduleRecoveryApproval | Unset
        if isinstance(_approval, Unset):
            approval = UNSET
        else:
            approval = ProjectBackupScheduleRecoveryApproval.from_dict(_approval)

        project_backup_schedule_recovery_preview = cls(
            plan_id=plan_id,
            project=project,
            project_id=project_id,
            database=database,
            database_id=database_id,
            scope=scope,
            environments=environments,
            first_run_status=first_run_status,
            observed_at=observed_at,
            status=status,
            reason_code=reason_code,
            first_run=first_run,
            reviewed_environment_ids=reviewed_environment_ids,
            schedule_revision=schedule_revision,
            first_run_error_code=first_run_error_code,
            refresh_plan=refresh_plan,
            approval=approval,
        )

        project_backup_schedule_recovery_preview.additional_properties = d
        return project_backup_schedule_recovery_preview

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
