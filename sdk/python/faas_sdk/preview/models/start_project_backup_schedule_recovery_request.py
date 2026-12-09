from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.backup_schedule_first_run_webhook_ref import BackupScheduleFirstRunWebhookRef


T = TypeVar("T", bound="StartProjectBackupScheduleRecoveryRequest")


@_attrs_define
class StartProjectBackupScheduleRecoveryRequest:
    """The recovery review digest and optional receiver for the exact retry."""

    plan_digest: str
    """Digest from the reviewed recovery preview."""
    recovery_webhook: BackupScheduleFirstRunWebhookRef | Unset = UNSET
    """An existing enabled app webhook in the reviewed project subscribed to the requested first-run event."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        plan_digest = self.plan_digest

        recovery_webhook: dict[str, Any] | Unset = UNSET
        if not isinstance(self.recovery_webhook, Unset):
            recovery_webhook = self.recovery_webhook.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "plan_digest": plan_digest,
            }
        )
        if recovery_webhook is not UNSET:
            field_dict["recovery_webhook"] = recovery_webhook

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.backup_schedule_first_run_webhook_ref import BackupScheduleFirstRunWebhookRef

        d = dict(src_dict)
        plan_digest = d.pop("plan_digest")

        _recovery_webhook = d.pop("recovery_webhook", UNSET)
        recovery_webhook: BackupScheduleFirstRunWebhookRef | Unset
        if isinstance(_recovery_webhook, Unset):
            recovery_webhook = UNSET
        else:
            recovery_webhook = BackupScheduleFirstRunWebhookRef.from_dict(_recovery_webhook)

        start_project_backup_schedule_recovery_request = cls(
            plan_digest=plan_digest,
            recovery_webhook=recovery_webhook,
        )

        start_project_backup_schedule_recovery_request.additional_properties = d
        return start_project_backup_schedule_recovery_request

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
