from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_backup_schedule_history_item_first_run_status import (
    ProjectBackupScheduleHistoryItemFirstRunStatus,
    check_project_backup_schedule_history_item_first_run_status,
)
from ..models.project_backup_schedule_history_item_headroom_gate import (
    ProjectBackupScheduleHistoryItemHeadroomGate,
    check_project_backup_schedule_history_item_headroom_gate,
)
from ..models.project_backup_schedule_history_item_issue_code import (
    ProjectBackupScheduleHistoryItemIssueCode,
    check_project_backup_schedule_history_item_issue_code,
)
from ..models.project_backup_schedule_history_item_revision_status import (
    ProjectBackupScheduleHistoryItemRevisionStatus,
    check_project_backup_schedule_history_item_revision_status,
)
from ..models.project_backup_schedule_history_item_scope import (
    ProjectBackupScheduleHistoryItemScope,
    check_project_backup_schedule_history_item_scope,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.backup_schedule_first_run_follow_up import BackupScheduleFirstRunFollowUp
    from ..models.backup_schedule_pending_diagnostics import BackupSchedulePendingDiagnostics
    from ..models.backup_schedule_recovery_next_step import BackupScheduleRecoveryNextStep
    from ..models.backup_schedule_recovery_receipt import BackupScheduleRecoveryReceipt
    from ..models.project_backup_schedule_history_check import ProjectBackupScheduleHistoryCheck
    from ..models.project_backup_schedule_history_environment import ProjectBackupScheduleHistoryEnvironment


T = TypeVar("T", bound="ProjectBackupScheduleHistoryItem")


@_attrs_define
class ProjectBackupScheduleHistoryItem:
    """A historical schedule change with the evidence for its first planned delivery."""

    plan_id: UUID
    database: str
    database_id: UUID
    previous_daily_at_utc: str
    daily_at_utc: str
    applied_at: datetime.datetime
    revision_status: ProjectBackupScheduleHistoryItemRevisionStatus
    """Current state of the saved schedule revision. Unknown means the applied plan has no matching revision
    record."""
    first_run_status: ProjectBackupScheduleHistoryItemFirstRunStatus
    headroom_gate: ProjectBackupScheduleHistoryItemHeadroomGate
    scope: ProjectBackupScheduleHistoryItemScope
    environments: list[ProjectBackupScheduleHistoryEnvironment]
    first_run: ProjectBackupScheduleHistoryCheck
    """Exact read-only API path and CLI arguments to inspect the first backup for this plan."""
    schedule_revision: UUID | Unset = UNSET
    error_code: str | Unset = UNSET
    reviewed_environment_ids: list[UUID] | Unset = UNSET
    issue_code: ProjectBackupScheduleHistoryItemIssueCode | Unset = UNSET
    """Present for a pending first run past its reviewed deadline in the project issues view."""
    deadline_at: datetime.datetime | Unset = UNSET
    """Earliest reviewed freshness expiry minus the requested minimum headroom."""
    observed_at: datetime.datetime | Unset = UNSET
    """Server observation time for the overdue issue."""
    limiting_environment_id: UUID | Unset = UNSET
    """Reviewed environment whose freshness expiry sets the overdue deadline."""
    scheduled_at: datetime.datetime | Unset = UNSET
    """Pinned first backup slot, included with issue diagnostics."""
    verification_run_id: UUID | Unset = UNSET
    """Pinned verification run, when recorded and issue diagnostics are requested."""
    minimum_headroom_seconds: int | Unset = UNSET
    """Minimum reviewed headroom, included with issue diagnostics."""
    pending_diagnostics: BackupSchedulePendingDiagnostics | Unset = UNSET
    """Recorded phase timing and next read for a pending reviewed first backup."""
    follow_up: BackupScheduleFirstRunFollowUp | Unset = UNSET
    """An exact command to inspect the outcome or preview a recovery action."""
    recovery: BackupScheduleRecoveryReceipt | Unset = UNSET
    """The linked recovery refresh and optional webhook delivery evidence."""
    recovery_status: ProjectBackupScheduleHistoryCheck | Unset = UNSET
    """Exact read-only API path and CLI arguments to inspect the first backup for this plan."""
    recovery_next_step: BackupScheduleRecoveryNextStep | Unset = UNSET
    """A read for the exact reviewed backup schedule and its linked recovery."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        plan_id = str(self.plan_id)

        database = self.database

        database_id = str(self.database_id)

        previous_daily_at_utc = self.previous_daily_at_utc

        daily_at_utc = self.daily_at_utc

        applied_at = self.applied_at.isoformat()

        revision_status: str = self.revision_status

        first_run_status: str = self.first_run_status

        headroom_gate: str = self.headroom_gate

        scope: str = self.scope

        environments = []
        for environments_item_data in self.environments:
            environments_item = environments_item_data.to_dict()
            environments.append(environments_item)

        first_run = self.first_run.to_dict()

        schedule_revision: str | Unset = UNSET
        if not isinstance(self.schedule_revision, Unset):
            schedule_revision = str(self.schedule_revision)

        error_code = self.error_code

        reviewed_environment_ids: list[str] | Unset = UNSET
        if not isinstance(self.reviewed_environment_ids, Unset):
            reviewed_environment_ids = []
            for reviewed_environment_ids_item_data in self.reviewed_environment_ids:
                reviewed_environment_ids_item = str(reviewed_environment_ids_item_data)
                reviewed_environment_ids.append(reviewed_environment_ids_item)

        issue_code: str | Unset = UNSET
        if not isinstance(self.issue_code, Unset):
            issue_code = self.issue_code

        deadline_at: str | Unset = UNSET
        if not isinstance(self.deadline_at, Unset):
            deadline_at = self.deadline_at.isoformat()

        observed_at: str | Unset = UNSET
        if not isinstance(self.observed_at, Unset):
            observed_at = self.observed_at.isoformat()

        limiting_environment_id: str | Unset = UNSET
        if not isinstance(self.limiting_environment_id, Unset):
            limiting_environment_id = str(self.limiting_environment_id)

        scheduled_at: str | Unset = UNSET
        if not isinstance(self.scheduled_at, Unset):
            scheduled_at = self.scheduled_at.isoformat()

        verification_run_id: str | Unset = UNSET
        if not isinstance(self.verification_run_id, Unset):
            verification_run_id = str(self.verification_run_id)

        minimum_headroom_seconds = self.minimum_headroom_seconds

        pending_diagnostics: dict[str, Any] | Unset = UNSET
        if not isinstance(self.pending_diagnostics, Unset):
            pending_diagnostics = self.pending_diagnostics.to_dict()

        follow_up: dict[str, Any] | Unset = UNSET
        if not isinstance(self.follow_up, Unset):
            follow_up = self.follow_up.to_dict()

        recovery: dict[str, Any] | Unset = UNSET
        if not isinstance(self.recovery, Unset):
            recovery = self.recovery.to_dict()

        recovery_status: dict[str, Any] | Unset = UNSET
        if not isinstance(self.recovery_status, Unset):
            recovery_status = self.recovery_status.to_dict()

        recovery_next_step: dict[str, Any] | Unset = UNSET
        if not isinstance(self.recovery_next_step, Unset):
            recovery_next_step = self.recovery_next_step.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "plan_id": plan_id,
                "database": database,
                "database_id": database_id,
                "previous_daily_at_utc": previous_daily_at_utc,
                "daily_at_utc": daily_at_utc,
                "applied_at": applied_at,
                "revision_status": revision_status,
                "first_run_status": first_run_status,
                "headroom_gate": headroom_gate,
                "scope": scope,
                "environments": environments,
                "first_run": first_run,
            }
        )
        if schedule_revision is not UNSET:
            field_dict["schedule_revision"] = schedule_revision
        if error_code is not UNSET:
            field_dict["error_code"] = error_code
        if reviewed_environment_ids is not UNSET:
            field_dict["reviewed_environment_ids"] = reviewed_environment_ids
        if issue_code is not UNSET:
            field_dict["issue_code"] = issue_code
        if deadline_at is not UNSET:
            field_dict["deadline_at"] = deadline_at
        if observed_at is not UNSET:
            field_dict["observed_at"] = observed_at
        if limiting_environment_id is not UNSET:
            field_dict["limiting_environment_id"] = limiting_environment_id
        if scheduled_at is not UNSET:
            field_dict["scheduled_at"] = scheduled_at
        if verification_run_id is not UNSET:
            field_dict["verification_run_id"] = verification_run_id
        if minimum_headroom_seconds is not UNSET:
            field_dict["minimum_headroom_seconds"] = minimum_headroom_seconds
        if pending_diagnostics is not UNSET:
            field_dict["pending_diagnostics"] = pending_diagnostics
        if follow_up is not UNSET:
            field_dict["follow_up"] = follow_up
        if recovery is not UNSET:
            field_dict["recovery"] = recovery
        if recovery_status is not UNSET:
            field_dict["recovery_status"] = recovery_status
        if recovery_next_step is not UNSET:
            field_dict["recovery_next_step"] = recovery_next_step

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.backup_schedule_first_run_follow_up import BackupScheduleFirstRunFollowUp
        from ..models.backup_schedule_pending_diagnostics import BackupSchedulePendingDiagnostics
        from ..models.backup_schedule_recovery_next_step import BackupScheduleRecoveryNextStep
        from ..models.backup_schedule_recovery_receipt import BackupScheduleRecoveryReceipt
        from ..models.project_backup_schedule_history_check import ProjectBackupScheduleHistoryCheck
        from ..models.project_backup_schedule_history_environment import ProjectBackupScheduleHistoryEnvironment

        d = dict(src_dict)
        plan_id = UUID(d.pop("plan_id"))

        database = d.pop("database")

        database_id = UUID(d.pop("database_id"))

        previous_daily_at_utc = d.pop("previous_daily_at_utc")

        daily_at_utc = d.pop("daily_at_utc")

        applied_at = datetime.datetime.fromisoformat(d.pop("applied_at"))

        revision_status = check_project_backup_schedule_history_item_revision_status(d.pop("revision_status"))

        first_run_status = check_project_backup_schedule_history_item_first_run_status(d.pop("first_run_status"))

        headroom_gate = check_project_backup_schedule_history_item_headroom_gate(d.pop("headroom_gate"))

        scope = check_project_backup_schedule_history_item_scope(d.pop("scope"))

        environments = []
        _environments = d.pop("environments")
        for environments_item_data in _environments:
            environments_item = ProjectBackupScheduleHistoryEnvironment.from_dict(environments_item_data)

            environments.append(environments_item)

        first_run = ProjectBackupScheduleHistoryCheck.from_dict(d.pop("first_run"))

        _schedule_revision = d.pop("schedule_revision", UNSET)
        schedule_revision: UUID | Unset
        if isinstance(_schedule_revision, Unset):
            schedule_revision = UNSET
        else:
            schedule_revision = UUID(_schedule_revision)

        error_code = d.pop("error_code", UNSET)

        _reviewed_environment_ids = d.pop("reviewed_environment_ids", UNSET)
        reviewed_environment_ids: list[UUID] | Unset = UNSET
        if _reviewed_environment_ids is not UNSET:
            reviewed_environment_ids = []
            for reviewed_environment_ids_item_data in _reviewed_environment_ids:
                reviewed_environment_ids_item = UUID(reviewed_environment_ids_item_data)

                reviewed_environment_ids.append(reviewed_environment_ids_item)

        _issue_code = d.pop("issue_code", UNSET)
        issue_code: ProjectBackupScheduleHistoryItemIssueCode | Unset
        if isinstance(_issue_code, Unset):
            issue_code = UNSET
        else:
            issue_code = check_project_backup_schedule_history_item_issue_code(_issue_code)

        _deadline_at = d.pop("deadline_at", UNSET)
        deadline_at: datetime.datetime | Unset
        if isinstance(_deadline_at, Unset):
            deadline_at = UNSET
        else:
            deadline_at = datetime.datetime.fromisoformat(_deadline_at)

        _observed_at = d.pop("observed_at", UNSET)
        observed_at: datetime.datetime | Unset
        if isinstance(_observed_at, Unset):
            observed_at = UNSET
        else:
            observed_at = datetime.datetime.fromisoformat(_observed_at)

        _limiting_environment_id = d.pop("limiting_environment_id", UNSET)
        limiting_environment_id: UUID | Unset
        if isinstance(_limiting_environment_id, Unset):
            limiting_environment_id = UNSET
        else:
            limiting_environment_id = UUID(_limiting_environment_id)

        _scheduled_at = d.pop("scheduled_at", UNSET)
        scheduled_at: datetime.datetime | Unset
        if isinstance(_scheduled_at, Unset):
            scheduled_at = UNSET
        else:
            scheduled_at = datetime.datetime.fromisoformat(_scheduled_at)

        _verification_run_id = d.pop("verification_run_id", UNSET)
        verification_run_id: UUID | Unset
        if isinstance(_verification_run_id, Unset):
            verification_run_id = UNSET
        else:
            verification_run_id = UUID(_verification_run_id)

        minimum_headroom_seconds = d.pop("minimum_headroom_seconds", UNSET)

        _pending_diagnostics = d.pop("pending_diagnostics", UNSET)
        pending_diagnostics: BackupSchedulePendingDiagnostics | Unset
        if isinstance(_pending_diagnostics, Unset):
            pending_diagnostics = UNSET
        else:
            pending_diagnostics = BackupSchedulePendingDiagnostics.from_dict(_pending_diagnostics)

        _follow_up = d.pop("follow_up", UNSET)
        follow_up: BackupScheduleFirstRunFollowUp | Unset
        if isinstance(_follow_up, Unset):
            follow_up = UNSET
        else:
            follow_up = BackupScheduleFirstRunFollowUp.from_dict(_follow_up)

        _recovery = d.pop("recovery", UNSET)
        recovery: BackupScheduleRecoveryReceipt | Unset
        if isinstance(_recovery, Unset):
            recovery = UNSET
        else:
            recovery = BackupScheduleRecoveryReceipt.from_dict(_recovery)

        _recovery_status = d.pop("recovery_status", UNSET)
        recovery_status: ProjectBackupScheduleHistoryCheck | Unset
        if isinstance(_recovery_status, Unset):
            recovery_status = UNSET
        else:
            recovery_status = ProjectBackupScheduleHistoryCheck.from_dict(_recovery_status)

        _recovery_next_step = d.pop("recovery_next_step", UNSET)
        recovery_next_step: BackupScheduleRecoveryNextStep | Unset
        if isinstance(_recovery_next_step, Unset):
            recovery_next_step = UNSET
        else:
            recovery_next_step = BackupScheduleRecoveryNextStep.from_dict(_recovery_next_step)

        project_backup_schedule_history_item = cls(
            plan_id=plan_id,
            database=database,
            database_id=database_id,
            previous_daily_at_utc=previous_daily_at_utc,
            daily_at_utc=daily_at_utc,
            applied_at=applied_at,
            revision_status=revision_status,
            first_run_status=first_run_status,
            headroom_gate=headroom_gate,
            scope=scope,
            environments=environments,
            first_run=first_run,
            schedule_revision=schedule_revision,
            error_code=error_code,
            reviewed_environment_ids=reviewed_environment_ids,
            issue_code=issue_code,
            deadline_at=deadline_at,
            observed_at=observed_at,
            limiting_environment_id=limiting_environment_id,
            scheduled_at=scheduled_at,
            verification_run_id=verification_run_id,
            minimum_headroom_seconds=minimum_headroom_seconds,
            pending_diagnostics=pending_diagnostics,
            follow_up=follow_up,
            recovery=recovery,
            recovery_status=recovery_status,
            recovery_next_step=recovery_next_step,
        )

        project_backup_schedule_history_item.additional_properties = d
        return project_backup_schedule_history_item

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
