from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_backup_schedule_change_receipt_status import (
    ProjectBackupScheduleChangeReceiptStatus,
    check_project_backup_schedule_change_receipt_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.backup_schedule_first_run_webhook_ref import BackupScheduleFirstRunWebhookRef


T = TypeVar("T", bound="ProjectBackupScheduleChangeReceipt")


@_attrs_define
class ProjectBackupScheduleChangeReceipt:
    """The result of applying a reviewed schedule change to its pinned database."""

    plan_id: UUID
    project_id: UUID
    database_id: UUID
    database: str
    status: ProjectBackupScheduleChangeReceiptStatus
    applied_at: datetime.datetime
    daily_at_utc: str
    next_run_at: datetime.datetime
    notify_first_run: bool | Unset = UNSET
    """First-run email was requested when applying this plan."""
    first_run_webhook: BackupScheduleFirstRunWebhookRef | Unset = UNSET
    """An existing enabled app webhook in the reviewed project subscribed to the requested first-run event."""
    first_run_overdue_webhook: BackupScheduleFirstRunWebhookRef | Unset = UNSET
    """An existing enabled app webhook in the reviewed project subscribed to the requested first-run event."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        plan_id = str(self.plan_id)

        project_id = str(self.project_id)

        database_id = str(self.database_id)

        database = self.database

        status: str = self.status

        applied_at = self.applied_at.isoformat()

        daily_at_utc = self.daily_at_utc

        next_run_at = self.next_run_at.isoformat()

        notify_first_run = self.notify_first_run

        first_run_webhook: dict[str, Any] | Unset = UNSET
        if not isinstance(self.first_run_webhook, Unset):
            first_run_webhook = self.first_run_webhook.to_dict()

        first_run_overdue_webhook: dict[str, Any] | Unset = UNSET
        if not isinstance(self.first_run_overdue_webhook, Unset):
            first_run_overdue_webhook = self.first_run_overdue_webhook.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "plan_id": plan_id,
                "project_id": project_id,
                "database_id": database_id,
                "database": database,
                "status": status,
                "applied_at": applied_at,
                "daily_at_utc": daily_at_utc,
                "next_run_at": next_run_at,
            }
        )
        if notify_first_run is not UNSET:
            field_dict["notify_first_run"] = notify_first_run
        if first_run_webhook is not UNSET:
            field_dict["first_run_webhook"] = first_run_webhook
        if first_run_overdue_webhook is not UNSET:
            field_dict["first_run_overdue_webhook"] = first_run_overdue_webhook

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.backup_schedule_first_run_webhook_ref import BackupScheduleFirstRunWebhookRef

        d = dict(src_dict)
        plan_id = UUID(d.pop("plan_id"))

        project_id = UUID(d.pop("project_id"))

        database_id = UUID(d.pop("database_id"))

        database = d.pop("database")

        status = check_project_backup_schedule_change_receipt_status(d.pop("status"))

        applied_at = datetime.datetime.fromisoformat(d.pop("applied_at"))

        daily_at_utc = d.pop("daily_at_utc")

        next_run_at = datetime.datetime.fromisoformat(d.pop("next_run_at"))

        notify_first_run = d.pop("notify_first_run", UNSET)

        _first_run_webhook = d.pop("first_run_webhook", UNSET)
        first_run_webhook: BackupScheduleFirstRunWebhookRef | Unset
        if isinstance(_first_run_webhook, Unset):
            first_run_webhook = UNSET
        else:
            first_run_webhook = BackupScheduleFirstRunWebhookRef.from_dict(_first_run_webhook)

        _first_run_overdue_webhook = d.pop("first_run_overdue_webhook", UNSET)
        first_run_overdue_webhook: BackupScheduleFirstRunWebhookRef | Unset
        if isinstance(_first_run_overdue_webhook, Unset):
            first_run_overdue_webhook = UNSET
        else:
            first_run_overdue_webhook = BackupScheduleFirstRunWebhookRef.from_dict(_first_run_overdue_webhook)

        project_backup_schedule_change_receipt = cls(
            plan_id=plan_id,
            project_id=project_id,
            database_id=database_id,
            database=database,
            status=status,
            applied_at=applied_at,
            daily_at_utc=daily_at_utc,
            next_run_at=next_run_at,
            notify_first_run=notify_first_run,
            first_run_webhook=first_run_webhook,
            first_run_overdue_webhook=first_run_overdue_webhook,
        )

        project_backup_schedule_change_receipt.additional_properties = d
        return project_backup_schedule_change_receipt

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
