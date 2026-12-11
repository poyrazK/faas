from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.backup_schedule_first_run_webhook_ref import BackupScheduleFirstRunWebhookRef


T = TypeVar("T", bound="ApplyProjectBackupScheduleChangeRequest")


@_attrs_define
class ApplyProjectBackupScheduleChangeRequest:
    """The exact database and approval digest for applying a reviewed schedule."""

    database: str
    """Database name or UUID to apply the reviewed schedule change to."""
    notify_first_run: bool | Unset = UNSET
    """Request one email to the account or organization owner when the first backup reaches a final result."""
    first_run_webhook: BackupScheduleFirstRunWebhookRef | Unset = UNSET
    """An existing enabled app webhook in the reviewed project subscribed to the requested first-run event."""
    first_run_overdue_webhook: BackupScheduleFirstRunWebhookRef | Unset = UNSET
    """An existing enabled app webhook in the reviewed project subscribed to the requested first-run event."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        database = self.database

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
                "database": database,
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
        database = d.pop("database")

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

        apply_project_backup_schedule_change_request = cls(
            database=database,
            notify_first_run=notify_first_run,
            first_run_webhook=first_run_webhook,
            first_run_overdue_webhook=first_run_overdue_webhook,
        )

        apply_project_backup_schedule_change_request.additional_properties = d
        return apply_project_backup_schedule_change_request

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
