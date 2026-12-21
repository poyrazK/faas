from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.backup_schedule_first_run_webhook_delivery_status import (
    BackupScheduleFirstRunWebhookDeliveryStatus,
    check_backup_schedule_first_run_webhook_delivery_status,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="BackupScheduleFirstRunWebhookDelivery")


@_attrs_define
class BackupScheduleFirstRunWebhookDelivery:
    """Delivery progress for a first-run webhook selected when the reviewed schedule was applied."""

    app_id: UUID
    webhook_id: UUID
    status: BackupScheduleFirstRunWebhookDeliveryStatus
    attempt: int
    delivery_id: UUID | Unset = UNSET
    """Stable identifier assigned when the signed delivery is queued."""
    delivered_at: datetime.datetime | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app_id = str(self.app_id)

        webhook_id = str(self.webhook_id)

        status: str = self.status

        attempt = self.attempt

        delivery_id: str | Unset = UNSET
        if not isinstance(self.delivery_id, Unset):
            delivery_id = str(self.delivery_id)

        delivered_at: str | Unset = UNSET
        if not isinstance(self.delivered_at, Unset):
            delivered_at = self.delivered_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app_id": app_id,
                "webhook_id": webhook_id,
                "status": status,
                "attempt": attempt,
            }
        )
        if delivery_id is not UNSET:
            field_dict["delivery_id"] = delivery_id
        if delivered_at is not UNSET:
            field_dict["delivered_at"] = delivered_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        app_id = UUID(d.pop("app_id"))

        webhook_id = UUID(d.pop("webhook_id"))

        status = check_backup_schedule_first_run_webhook_delivery_status(d.pop("status"))

        attempt = d.pop("attempt")

        _delivery_id = d.pop("delivery_id", UNSET)
        delivery_id: UUID | Unset
        if isinstance(_delivery_id, Unset):
            delivery_id = UNSET
        else:
            delivery_id = UUID(_delivery_id)

        _delivered_at = d.pop("delivered_at", UNSET)
        delivered_at: datetime.datetime | Unset
        if isinstance(_delivered_at, Unset):
            delivered_at = UNSET
        else:
            delivered_at = datetime.datetime.fromisoformat(_delivered_at)

        backup_schedule_first_run_webhook_delivery = cls(
            app_id=app_id,
            webhook_id=webhook_id,
            status=status,
            attempt=attempt,
            delivery_id=delivery_id,
            delivered_at=delivered_at,
        )

        backup_schedule_first_run_webhook_delivery.additional_properties = d
        return backup_schedule_first_run_webhook_delivery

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
