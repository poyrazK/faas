from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_backup_schedule_recovery_status_scope import (
    ProjectBackupScheduleRecoveryStatusScope,
    check_project_backup_schedule_recovery_status_scope,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.backup_schedule_promotion_check import BackupSchedulePromotionCheck
    from ..models.backup_schedule_promotion_recheck import BackupSchedulePromotionRecheck
    from ..models.backup_schedule_recovery_receipt import BackupScheduleRecoveryReceipt
    from ..models.project_backup_schedule_history_check import ProjectBackupScheduleHistoryCheck
    from ..models.project_backup_schedule_history_environment import ProjectBackupScheduleHistoryEnvironment


T = TypeVar("T", bound="ProjectBackupScheduleRecoveryStatus")


@_attrs_define
class ProjectBackupScheduleRecoveryStatus:
    """The tracked recovery attempt and a fresh check of its promotion evidence."""

    plan_id: UUID
    project: str
    project_id: UUID
    database: str
    database_id: UUID
    scope: ProjectBackupScheduleRecoveryStatusScope
    environments: list[ProjectBackupScheduleHistoryEnvironment]
    first_run_status: str
    first_run: ProjectBackupScheduleHistoryCheck
    """Exact read-only API path and CLI arguments to inspect the first backup for this plan."""
    recovery: BackupScheduleRecoveryReceipt
    """The linked recovery refresh and optional webhook delivery evidence."""
    promotion_checks: list[BackupSchedulePromotionCheck]
    reviewed_environment_ids: list[UUID] | Unset = UNSET
    schedule_revision: UUID | Unset = UNSET
    """Backup schedule revision recorded in this recovery status."""
    first_run_error_code: str | Unset = UNSET
    promotion_recheck: BackupSchedulePromotionRecheck | Unset = UNSET
    """Promotion backup policy verdicts re-evaluated after the recovery export."""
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

        first_run = self.first_run.to_dict()

        recovery = self.recovery.to_dict()

        promotion_checks = []
        for promotion_checks_item_data in self.promotion_checks:
            promotion_checks_item = promotion_checks_item_data.to_dict()
            promotion_checks.append(promotion_checks_item)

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

        promotion_recheck: dict[str, Any] | Unset = UNSET
        if not isinstance(self.promotion_recheck, Unset):
            promotion_recheck = self.promotion_recheck.to_dict()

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
                "first_run": first_run,
                "recovery": recovery,
                "promotion_checks": promotion_checks,
            }
        )
        if reviewed_environment_ids is not UNSET:
            field_dict["reviewed_environment_ids"] = reviewed_environment_ids
        if schedule_revision is not UNSET:
            field_dict["schedule_revision"] = schedule_revision
        if first_run_error_code is not UNSET:
            field_dict["first_run_error_code"] = first_run_error_code
        if promotion_recheck is not UNSET:
            field_dict["promotion_recheck"] = promotion_recheck

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.backup_schedule_promotion_check import BackupSchedulePromotionCheck
        from ..models.backup_schedule_promotion_recheck import BackupSchedulePromotionRecheck
        from ..models.backup_schedule_recovery_receipt import BackupScheduleRecoveryReceipt
        from ..models.project_backup_schedule_history_check import ProjectBackupScheduleHistoryCheck
        from ..models.project_backup_schedule_history_environment import ProjectBackupScheduleHistoryEnvironment

        d = dict(src_dict)
        plan_id = UUID(d.pop("plan_id"))

        project = d.pop("project")

        project_id = UUID(d.pop("project_id"))

        database = d.pop("database")

        database_id = UUID(d.pop("database_id"))

        scope = check_project_backup_schedule_recovery_status_scope(d.pop("scope"))

        environments = []
        _environments = d.pop("environments")
        for environments_item_data in _environments:
            environments_item = ProjectBackupScheduleHistoryEnvironment.from_dict(environments_item_data)

            environments.append(environments_item)

        first_run_status = d.pop("first_run_status")

        first_run = ProjectBackupScheduleHistoryCheck.from_dict(d.pop("first_run"))

        recovery = BackupScheduleRecoveryReceipt.from_dict(d.pop("recovery"))

        promotion_checks = []
        _promotion_checks = d.pop("promotion_checks")
        for promotion_checks_item_data in _promotion_checks:
            promotion_checks_item = BackupSchedulePromotionCheck.from_dict(promotion_checks_item_data)

            promotion_checks.append(promotion_checks_item)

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

        _promotion_recheck = d.pop("promotion_recheck", UNSET)
        promotion_recheck: BackupSchedulePromotionRecheck | Unset
        if isinstance(_promotion_recheck, Unset):
            promotion_recheck = UNSET
        else:
            promotion_recheck = BackupSchedulePromotionRecheck.from_dict(_promotion_recheck)

        project_backup_schedule_recovery_status = cls(
            plan_id=plan_id,
            project=project,
            project_id=project_id,
            database=database,
            database_id=database_id,
            scope=scope,
            environments=environments,
            first_run_status=first_run_status,
            first_run=first_run,
            recovery=recovery,
            promotion_checks=promotion_checks,
            reviewed_environment_ids=reviewed_environment_ids,
            schedule_revision=schedule_revision,
            first_run_error_code=first_run_error_code,
            promotion_recheck=promotion_recheck,
        )

        project_backup_schedule_recovery_status.additional_properties = d
        return project_backup_schedule_recovery_status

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
