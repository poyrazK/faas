from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_backup_schedule_first_run_headroom_gate import (
    ProjectBackupScheduleFirstRunHeadroomGate,
    check_project_backup_schedule_first_run_headroom_gate,
)
from ..models.project_backup_schedule_first_run_scope import (
    ProjectBackupScheduleFirstRunScope,
    check_project_backup_schedule_first_run_scope,
)
from ..models.project_backup_schedule_first_run_status import (
    ProjectBackupScheduleFirstRunStatus,
    check_project_backup_schedule_first_run_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.backup_schedule_first_run_follow_up import BackupScheduleFirstRunFollowUp
    from ..models.backup_schedule_first_run_notification import BackupScheduleFirstRunNotification
    from ..models.backup_schedule_first_run_webhook_delivery import BackupScheduleFirstRunWebhookDelivery
    from ..models.backup_schedule_pending_diagnostics import BackupSchedulePendingDiagnostics
    from ..models.backup_schedule_recovery_next_step import BackupScheduleRecoveryNextStep
    from ..models.backup_schedule_recovery_receipt import BackupScheduleRecoveryReceipt
    from ..models.project_backup_schedule_first_run_environment import ProjectBackupScheduleFirstRunEnvironment


T = TypeVar("T", bound="ProjectBackupScheduleFirstRun")


@_attrs_define
class ProjectBackupScheduleFirstRun:
    """The first scheduled delivery and verification after applying a reviewed change."""

    plan_id: UUID
    project: str
    project_id: UUID
    database: str
    database_id: UUID
    status: ProjectBackupScheduleFirstRunStatus
    scope: ProjectBackupScheduleFirstRunScope
    minimum_headroom_seconds: int
    environments: list[ProjectBackupScheduleFirstRunEnvironment]
    headroom_gate: ProjectBackupScheduleFirstRunHeadroomGate | Unset = UNSET
    """Automation verdict derived from the first-run status. Present on servers with first-run gating."""
    notification: BackupScheduleFirstRunNotification | Unset = UNSET
    """Email delivery status for the reviewed schedule's first backup result."""
    webhook_delivery: BackupScheduleFirstRunWebhookDelivery | Unset = UNSET
    """Delivery progress for a first-run webhook selected when the reviewed schedule was applied."""
    overdue_webhook_delivery: BackupScheduleFirstRunWebhookDelivery | Unset = UNSET
    """Delivery progress for a first-run webhook selected when the reviewed schedule was applied."""
    pending_diagnostics: BackupSchedulePendingDiagnostics | Unset = UNSET
    """Recorded phase timing and next read for a pending reviewed first backup."""
    follow_up: BackupScheduleFirstRunFollowUp | Unset = UNSET
    """An exact command to inspect the outcome or preview a recovery action."""
    recovery: BackupScheduleRecoveryReceipt | Unset = UNSET
    """The linked recovery refresh and optional webhook delivery evidence."""
    recovery_next_step: BackupScheduleRecoveryNextStep | Unset = UNSET
    """A read for the exact reviewed backup schedule and its linked recovery."""
    reviewed_environment_ids: list[UUID] | Unset = UNSET
    """Explicit environment selectors saved with a selected-scope review."""
    error_code: str | Unset = UNSET
    schedule_revision: UUID | Unset = UNSET
    scheduled_at: datetime.datetime | Unset = UNSET
    run_id: UUID | Unset = UNSET
    started_at: datetime.datetime | Unset = UNSET
    delivered_at: datetime.datetime | Unset = UNSET
    verification_run_id: UUID | Unset = UNSET
    completed_at: datetime.datetime | Unset = UNSET
    limiting_environment_id: UUID | Unset = UNSET
    minimum_actual_headroom_seconds: float | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        plan_id = str(self.plan_id)

        project = self.project

        project_id = str(self.project_id)

        database = self.database

        database_id = str(self.database_id)

        status: str = self.status

        scope: str = self.scope

        minimum_headroom_seconds = self.minimum_headroom_seconds

        environments = []
        for environments_item_data in self.environments:
            environments_item = environments_item_data.to_dict()
            environments.append(environments_item)

        headroom_gate: str | Unset = UNSET
        if not isinstance(self.headroom_gate, Unset):
            headroom_gate = self.headroom_gate

        notification: dict[str, Any] | Unset = UNSET
        if not isinstance(self.notification, Unset):
            notification = self.notification.to_dict()

        webhook_delivery: dict[str, Any] | Unset = UNSET
        if not isinstance(self.webhook_delivery, Unset):
            webhook_delivery = self.webhook_delivery.to_dict()

        overdue_webhook_delivery: dict[str, Any] | Unset = UNSET
        if not isinstance(self.overdue_webhook_delivery, Unset):
            overdue_webhook_delivery = self.overdue_webhook_delivery.to_dict()

        pending_diagnostics: dict[str, Any] | Unset = UNSET
        if not isinstance(self.pending_diagnostics, Unset):
            pending_diagnostics = self.pending_diagnostics.to_dict()

        follow_up: dict[str, Any] | Unset = UNSET
        if not isinstance(self.follow_up, Unset):
            follow_up = self.follow_up.to_dict()

        recovery: dict[str, Any] | Unset = UNSET
        if not isinstance(self.recovery, Unset):
            recovery = self.recovery.to_dict()

        recovery_next_step: dict[str, Any] | Unset = UNSET
        if not isinstance(self.recovery_next_step, Unset):
            recovery_next_step = self.recovery_next_step.to_dict()

        reviewed_environment_ids: list[str] | Unset = UNSET
        if not isinstance(self.reviewed_environment_ids, Unset):
            reviewed_environment_ids = []
            for reviewed_environment_ids_item_data in self.reviewed_environment_ids:
                reviewed_environment_ids_item = str(reviewed_environment_ids_item_data)
                reviewed_environment_ids.append(reviewed_environment_ids_item)

        error_code = self.error_code

        schedule_revision: str | Unset = UNSET
        if not isinstance(self.schedule_revision, Unset):
            schedule_revision = str(self.schedule_revision)

        scheduled_at: str | Unset = UNSET
        if not isinstance(self.scheduled_at, Unset):
            scheduled_at = self.scheduled_at.isoformat()

        run_id: str | Unset = UNSET
        if not isinstance(self.run_id, Unset):
            run_id = str(self.run_id)

        started_at: str | Unset = UNSET
        if not isinstance(self.started_at, Unset):
            started_at = self.started_at.isoformat()

        delivered_at: str | Unset = UNSET
        if not isinstance(self.delivered_at, Unset):
            delivered_at = self.delivered_at.isoformat()

        verification_run_id: str | Unset = UNSET
        if not isinstance(self.verification_run_id, Unset):
            verification_run_id = str(self.verification_run_id)

        completed_at: str | Unset = UNSET
        if not isinstance(self.completed_at, Unset):
            completed_at = self.completed_at.isoformat()

        limiting_environment_id: str | Unset = UNSET
        if not isinstance(self.limiting_environment_id, Unset):
            limiting_environment_id = str(self.limiting_environment_id)

        minimum_actual_headroom_seconds = self.minimum_actual_headroom_seconds

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "plan_id": plan_id,
                "project": project,
                "project_id": project_id,
                "database": database,
                "database_id": database_id,
                "status": status,
                "scope": scope,
                "minimum_headroom_seconds": minimum_headroom_seconds,
                "environments": environments,
            }
        )
        if headroom_gate is not UNSET:
            field_dict["headroom_gate"] = headroom_gate
        if notification is not UNSET:
            field_dict["notification"] = notification
        if webhook_delivery is not UNSET:
            field_dict["webhook_delivery"] = webhook_delivery
        if overdue_webhook_delivery is not UNSET:
            field_dict["overdue_webhook_delivery"] = overdue_webhook_delivery
        if pending_diagnostics is not UNSET:
            field_dict["pending_diagnostics"] = pending_diagnostics
        if follow_up is not UNSET:
            field_dict["follow_up"] = follow_up
        if recovery is not UNSET:
            field_dict["recovery"] = recovery
        if recovery_next_step is not UNSET:
            field_dict["recovery_next_step"] = recovery_next_step
        if reviewed_environment_ids is not UNSET:
            field_dict["reviewed_environment_ids"] = reviewed_environment_ids
        if error_code is not UNSET:
            field_dict["error_code"] = error_code
        if schedule_revision is not UNSET:
            field_dict["schedule_revision"] = schedule_revision
        if scheduled_at is not UNSET:
            field_dict["scheduled_at"] = scheduled_at
        if run_id is not UNSET:
            field_dict["run_id"] = run_id
        if started_at is not UNSET:
            field_dict["started_at"] = started_at
        if delivered_at is not UNSET:
            field_dict["delivered_at"] = delivered_at
        if verification_run_id is not UNSET:
            field_dict["verification_run_id"] = verification_run_id
        if completed_at is not UNSET:
            field_dict["completed_at"] = completed_at
        if limiting_environment_id is not UNSET:
            field_dict["limiting_environment_id"] = limiting_environment_id
        if minimum_actual_headroom_seconds is not UNSET:
            field_dict["minimum_actual_headroom_seconds"] = minimum_actual_headroom_seconds

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.backup_schedule_first_run_follow_up import BackupScheduleFirstRunFollowUp
        from ..models.backup_schedule_first_run_notification import BackupScheduleFirstRunNotification
        from ..models.backup_schedule_first_run_webhook_delivery import BackupScheduleFirstRunWebhookDelivery
        from ..models.backup_schedule_pending_diagnostics import BackupSchedulePendingDiagnostics
        from ..models.backup_schedule_recovery_next_step import BackupScheduleRecoveryNextStep
        from ..models.backup_schedule_recovery_receipt import BackupScheduleRecoveryReceipt
        from ..models.project_backup_schedule_first_run_environment import ProjectBackupScheduleFirstRunEnvironment

        d = dict(src_dict)
        plan_id = UUID(d.pop("plan_id"))

        project = d.pop("project")

        project_id = UUID(d.pop("project_id"))

        database = d.pop("database")

        database_id = UUID(d.pop("database_id"))

        status = check_project_backup_schedule_first_run_status(d.pop("status"))

        scope = check_project_backup_schedule_first_run_scope(d.pop("scope"))

        minimum_headroom_seconds = d.pop("minimum_headroom_seconds")

        environments = []
        _environments = d.pop("environments")
        for environments_item_data in _environments:
            environments_item = ProjectBackupScheduleFirstRunEnvironment.from_dict(environments_item_data)

            environments.append(environments_item)

        _headroom_gate = d.pop("headroom_gate", UNSET)
        headroom_gate: ProjectBackupScheduleFirstRunHeadroomGate | Unset
        if isinstance(_headroom_gate, Unset):
            headroom_gate = UNSET
        else:
            headroom_gate = check_project_backup_schedule_first_run_headroom_gate(_headroom_gate)

        _notification = d.pop("notification", UNSET)
        notification: BackupScheduleFirstRunNotification | Unset
        if isinstance(_notification, Unset):
            notification = UNSET
        else:
            notification = BackupScheduleFirstRunNotification.from_dict(_notification)

        _webhook_delivery = d.pop("webhook_delivery", UNSET)
        webhook_delivery: BackupScheduleFirstRunWebhookDelivery | Unset
        if isinstance(_webhook_delivery, Unset):
            webhook_delivery = UNSET
        else:
            webhook_delivery = BackupScheduleFirstRunWebhookDelivery.from_dict(_webhook_delivery)

        _overdue_webhook_delivery = d.pop("overdue_webhook_delivery", UNSET)
        overdue_webhook_delivery: BackupScheduleFirstRunWebhookDelivery | Unset
        if isinstance(_overdue_webhook_delivery, Unset):
            overdue_webhook_delivery = UNSET
        else:
            overdue_webhook_delivery = BackupScheduleFirstRunWebhookDelivery.from_dict(_overdue_webhook_delivery)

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

        _recovery_next_step = d.pop("recovery_next_step", UNSET)
        recovery_next_step: BackupScheduleRecoveryNextStep | Unset
        if isinstance(_recovery_next_step, Unset):
            recovery_next_step = UNSET
        else:
            recovery_next_step = BackupScheduleRecoveryNextStep.from_dict(_recovery_next_step)

        _reviewed_environment_ids = d.pop("reviewed_environment_ids", UNSET)
        reviewed_environment_ids: list[UUID] | Unset = UNSET
        if _reviewed_environment_ids is not UNSET:
            reviewed_environment_ids = []
            for reviewed_environment_ids_item_data in _reviewed_environment_ids:
                reviewed_environment_ids_item = UUID(reviewed_environment_ids_item_data)

                reviewed_environment_ids.append(reviewed_environment_ids_item)

        error_code = d.pop("error_code", UNSET)

        _schedule_revision = d.pop("schedule_revision", UNSET)
        schedule_revision: UUID | Unset
        if isinstance(_schedule_revision, Unset):
            schedule_revision = UNSET
        else:
            schedule_revision = UUID(_schedule_revision)

        _scheduled_at = d.pop("scheduled_at", UNSET)
        scheduled_at: datetime.datetime | Unset
        if isinstance(_scheduled_at, Unset):
            scheduled_at = UNSET
        else:
            scheduled_at = datetime.datetime.fromisoformat(_scheduled_at)

        _run_id = d.pop("run_id", UNSET)
        run_id: UUID | Unset
        if isinstance(_run_id, Unset):
            run_id = UNSET
        else:
            run_id = UUID(_run_id)

        _started_at = d.pop("started_at", UNSET)
        started_at: datetime.datetime | Unset
        if isinstance(_started_at, Unset):
            started_at = UNSET
        else:
            started_at = datetime.datetime.fromisoformat(_started_at)

        _delivered_at = d.pop("delivered_at", UNSET)
        delivered_at: datetime.datetime | Unset
        if isinstance(_delivered_at, Unset):
            delivered_at = UNSET
        else:
            delivered_at = datetime.datetime.fromisoformat(_delivered_at)

        _verification_run_id = d.pop("verification_run_id", UNSET)
        verification_run_id: UUID | Unset
        if isinstance(_verification_run_id, Unset):
            verification_run_id = UNSET
        else:
            verification_run_id = UUID(_verification_run_id)

        _completed_at = d.pop("completed_at", UNSET)
        completed_at: datetime.datetime | Unset
        if isinstance(_completed_at, Unset):
            completed_at = UNSET
        else:
            completed_at = datetime.datetime.fromisoformat(_completed_at)

        _limiting_environment_id = d.pop("limiting_environment_id", UNSET)
        limiting_environment_id: UUID | Unset
        if isinstance(_limiting_environment_id, Unset):
            limiting_environment_id = UNSET
        else:
            limiting_environment_id = UUID(_limiting_environment_id)

        minimum_actual_headroom_seconds = d.pop("minimum_actual_headroom_seconds", UNSET)

        project_backup_schedule_first_run = cls(
            plan_id=plan_id,
            project=project,
            project_id=project_id,
            database=database,
            database_id=database_id,
            status=status,
            scope=scope,
            minimum_headroom_seconds=minimum_headroom_seconds,
            environments=environments,
            headroom_gate=headroom_gate,
            notification=notification,
            webhook_delivery=webhook_delivery,
            overdue_webhook_delivery=overdue_webhook_delivery,
            pending_diagnostics=pending_diagnostics,
            follow_up=follow_up,
            recovery=recovery,
            recovery_next_step=recovery_next_step,
            reviewed_environment_ids=reviewed_environment_ids,
            error_code=error_code,
            schedule_revision=schedule_revision,
            scheduled_at=scheduled_at,
            run_id=run_id,
            started_at=started_at,
            delivered_at=delivered_at,
            verification_run_id=verification_run_id,
            completed_at=completed_at,
            limiting_environment_id=limiting_environment_id,
            minimum_actual_headroom_seconds=minimum_actual_headroom_seconds,
        )

        project_backup_schedule_first_run.additional_properties = d
        return project_backup_schedule_first_run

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
