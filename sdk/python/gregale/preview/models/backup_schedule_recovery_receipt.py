from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.backup_schedule_recovery_receipt_refresh_state import (
    BackupScheduleRecoveryReceiptRefreshState,
    check_backup_schedule_recovery_receipt_refresh_state,
)
from ..models.backup_schedule_recovery_receipt_status import (
    BackupScheduleRecoveryReceiptStatus,
    check_backup_schedule_recovery_receipt_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.backup_schedule_first_run_webhook_delivery import BackupScheduleFirstRunWebhookDelivery


T = TypeVar("T", bound="BackupScheduleRecoveryReceipt")


@_attrs_define
class BackupScheduleRecoveryReceipt:
    """The linked recovery refresh and optional webhook delivery evidence."""

    status: BackupScheduleRecoveryReceiptStatus
    operation_id: UUID | Unset = UNSET
    refresh_state: BackupScheduleRecoveryReceiptRefreshState | Unset = UNSET
    started_at: datetime.datetime | Unset = UNSET
    finished_at: datetime.datetime | Unset = UNSET
    archive_id: UUID | Unset = UNSET
    verification_run_id: UUID | Unset = UNSET
    error_code: str | Unset = UNSET
    webhook_delivery: BackupScheduleFirstRunWebhookDelivery | Unset = UNSET
    """Delivery progress for a first-run webhook selected when the reviewed schedule was applied."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        operation_id: str | Unset = UNSET
        if not isinstance(self.operation_id, Unset):
            operation_id = str(self.operation_id)

        refresh_state: str | Unset = UNSET
        if not isinstance(self.refresh_state, Unset):
            refresh_state = self.refresh_state

        started_at: str | Unset = UNSET
        if not isinstance(self.started_at, Unset):
            started_at = self.started_at.isoformat()

        finished_at: str | Unset = UNSET
        if not isinstance(self.finished_at, Unset):
            finished_at = self.finished_at.isoformat()

        archive_id: str | Unset = UNSET
        if not isinstance(self.archive_id, Unset):
            archive_id = str(self.archive_id)

        verification_run_id: str | Unset = UNSET
        if not isinstance(self.verification_run_id, Unset):
            verification_run_id = str(self.verification_run_id)

        error_code = self.error_code

        webhook_delivery: dict[str, Any] | Unset = UNSET
        if not isinstance(self.webhook_delivery, Unset):
            webhook_delivery = self.webhook_delivery.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
            }
        )
        if operation_id is not UNSET:
            field_dict["operation_id"] = operation_id
        if refresh_state is not UNSET:
            field_dict["refresh_state"] = refresh_state
        if started_at is not UNSET:
            field_dict["started_at"] = started_at
        if finished_at is not UNSET:
            field_dict["finished_at"] = finished_at
        if archive_id is not UNSET:
            field_dict["archive_id"] = archive_id
        if verification_run_id is not UNSET:
            field_dict["verification_run_id"] = verification_run_id
        if error_code is not UNSET:
            field_dict["error_code"] = error_code
        if webhook_delivery is not UNSET:
            field_dict["webhook_delivery"] = webhook_delivery

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.backup_schedule_first_run_webhook_delivery import BackupScheduleFirstRunWebhookDelivery

        d = dict(src_dict)
        status = check_backup_schedule_recovery_receipt_status(d.pop("status"))

        _operation_id = d.pop("operation_id", UNSET)
        operation_id: UUID | Unset
        if isinstance(_operation_id, Unset):
            operation_id = UNSET
        else:
            operation_id = UUID(_operation_id)

        _refresh_state = d.pop("refresh_state", UNSET)
        refresh_state: BackupScheduleRecoveryReceiptRefreshState | Unset
        if isinstance(_refresh_state, Unset):
            refresh_state = UNSET
        else:
            refresh_state = check_backup_schedule_recovery_receipt_refresh_state(_refresh_state)

        _started_at = d.pop("started_at", UNSET)
        started_at: datetime.datetime | Unset
        if isinstance(_started_at, Unset):
            started_at = UNSET
        else:
            started_at = datetime.datetime.fromisoformat(_started_at)

        _finished_at = d.pop("finished_at", UNSET)
        finished_at: datetime.datetime | Unset
        if isinstance(_finished_at, Unset):
            finished_at = UNSET
        else:
            finished_at = datetime.datetime.fromisoformat(_finished_at)

        _archive_id = d.pop("archive_id", UNSET)
        archive_id: UUID | Unset
        if isinstance(_archive_id, Unset):
            archive_id = UNSET
        else:
            archive_id = UUID(_archive_id)

        _verification_run_id = d.pop("verification_run_id", UNSET)
        verification_run_id: UUID | Unset
        if isinstance(_verification_run_id, Unset):
            verification_run_id = UNSET
        else:
            verification_run_id = UUID(_verification_run_id)

        error_code = d.pop("error_code", UNSET)

        _webhook_delivery = d.pop("webhook_delivery", UNSET)
        webhook_delivery: BackupScheduleFirstRunWebhookDelivery | Unset
        if isinstance(_webhook_delivery, Unset):
            webhook_delivery = UNSET
        else:
            webhook_delivery = BackupScheduleFirstRunWebhookDelivery.from_dict(_webhook_delivery)

        backup_schedule_recovery_receipt = cls(
            status=status,
            operation_id=operation_id,
            refresh_state=refresh_state,
            started_at=started_at,
            finished_at=finished_at,
            archive_id=archive_id,
            verification_run_id=verification_run_id,
            error_code=error_code,
            webhook_delivery=webhook_delivery,
        )

        backup_schedule_recovery_receipt.additional_properties = d
        return backup_schedule_recovery_receipt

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
