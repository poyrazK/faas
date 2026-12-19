from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.managed_postgres_recovery_alert_condition import (
    ManagedPostgresRecoveryAlertCondition,
    check_managed_postgres_recovery_alert_condition,
)
from ..models.managed_postgres_recovery_alert_email_status import (
    ManagedPostgresRecoveryAlertEmailStatus,
    check_managed_postgres_recovery_alert_email_status,
)
from ..models.managed_postgres_recovery_alert_resolution import (
    ManagedPostgresRecoveryAlertResolution,
    check_managed_postgres_recovery_alert_resolution,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.managed_postgres_recovery_action import ManagedPostgresRecoveryAction


T = TypeVar("T", bound="ManagedPostgresRecoveryAlert")


@_attrs_define
class ManagedPostgresRecoveryAlert:
    """A recorded recovery alert with its evidence, notification state and follow-up."""

    alert_id: UUID
    condition: ManagedPostgresRecoveryAlertCondition
    code: str
    next_action: str
    opened_at: datetime.datetime
    email_status: ManagedPostgresRecoveryAlertEmailStatus
    run_id: UUID | Unset = UNSET
    archive_id: UUID | Unset = UNSET
    """Archive associated with a portable backup alert."""
    scheduled_checks: bool | Unset = UNSET
    """Indicates that this alert uses scheduled row-check evidence."""
    schedule_revision: UUID | Unset = UNSET
    """Schedule revision evaluated for this alert."""
    failed_check_names: list[str] | Unset = UNSET
    """Names of failed row checks recorded for the drill."""
    action: ManagedPostgresRecoveryAction | Unset = UNSET
    """CLI follow-up scoped to the database and organization."""
    scheduled_action: ManagedPostgresRecoveryAction | Unset = UNSET
    """CLI follow-up scoped to the database and organization."""
    last_success_at: datetime.datetime | Unset = UNSET
    resolved_at: datetime.datetime | Unset = UNSET
    resolution: ManagedPostgresRecoveryAlertResolution | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        alert_id = str(self.alert_id)

        condition: str = self.condition

        code = self.code

        next_action = self.next_action

        opened_at = self.opened_at.isoformat()

        email_status: str = self.email_status

        run_id: str | Unset = UNSET
        if not isinstance(self.run_id, Unset):
            run_id = str(self.run_id)

        archive_id: str | Unset = UNSET
        if not isinstance(self.archive_id, Unset):
            archive_id = str(self.archive_id)

        scheduled_checks = self.scheduled_checks

        schedule_revision: str | Unset = UNSET
        if not isinstance(self.schedule_revision, Unset):
            schedule_revision = str(self.schedule_revision)

        failed_check_names: list[str] | Unset = UNSET
        if not isinstance(self.failed_check_names, Unset):
            failed_check_names = self.failed_check_names

        action: dict[str, Any] | Unset = UNSET
        if not isinstance(self.action, Unset):
            action = self.action.to_dict()

        scheduled_action: dict[str, Any] | Unset = UNSET
        if not isinstance(self.scheduled_action, Unset):
            scheduled_action = self.scheduled_action.to_dict()

        last_success_at: str | Unset = UNSET
        if not isinstance(self.last_success_at, Unset):
            last_success_at = self.last_success_at.isoformat()

        resolved_at: str | Unset = UNSET
        if not isinstance(self.resolved_at, Unset):
            resolved_at = self.resolved_at.isoformat()

        resolution: str | Unset = UNSET
        if not isinstance(self.resolution, Unset):
            resolution = self.resolution

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "alert_id": alert_id,
                "condition": condition,
                "code": code,
                "next_action": next_action,
                "opened_at": opened_at,
                "email_status": email_status,
            }
        )
        if run_id is not UNSET:
            field_dict["run_id"] = run_id
        if archive_id is not UNSET:
            field_dict["archive_id"] = archive_id
        if scheduled_checks is not UNSET:
            field_dict["scheduled_checks"] = scheduled_checks
        if schedule_revision is not UNSET:
            field_dict["schedule_revision"] = schedule_revision
        if failed_check_names is not UNSET:
            field_dict["failed_check_names"] = failed_check_names
        if action is not UNSET:
            field_dict["action"] = action
        if scheduled_action is not UNSET:
            field_dict["scheduled_action"] = scheduled_action
        if last_success_at is not UNSET:
            field_dict["last_success_at"] = last_success_at
        if resolved_at is not UNSET:
            field_dict["resolved_at"] = resolved_at
        if resolution is not UNSET:
            field_dict["resolution"] = resolution

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.managed_postgres_recovery_action import ManagedPostgresRecoveryAction

        d = dict(src_dict)
        alert_id = UUID(d.pop("alert_id"))

        condition = check_managed_postgres_recovery_alert_condition(d.pop("condition"))

        code = d.pop("code")

        next_action = d.pop("next_action")

        opened_at = datetime.datetime.fromisoformat(d.pop("opened_at"))

        email_status = check_managed_postgres_recovery_alert_email_status(d.pop("email_status"))

        _run_id = d.pop("run_id", UNSET)
        run_id: UUID | Unset
        if isinstance(_run_id, Unset):
            run_id = UNSET
        else:
            run_id = UUID(_run_id)

        _archive_id = d.pop("archive_id", UNSET)
        archive_id: UUID | Unset
        if isinstance(_archive_id, Unset):
            archive_id = UNSET
        else:
            archive_id = UUID(_archive_id)

        scheduled_checks = d.pop("scheduled_checks", UNSET)

        _schedule_revision = d.pop("schedule_revision", UNSET)
        schedule_revision: UUID | Unset
        if isinstance(_schedule_revision, Unset):
            schedule_revision = UNSET
        else:
            schedule_revision = UUID(_schedule_revision)

        failed_check_names = cast(list[str], d.pop("failed_check_names", UNSET))

        _action = d.pop("action", UNSET)
        action: ManagedPostgresRecoveryAction | Unset
        if isinstance(_action, Unset):
            action = UNSET
        else:
            action = ManagedPostgresRecoveryAction.from_dict(_action)

        _scheduled_action = d.pop("scheduled_action", UNSET)
        scheduled_action: ManagedPostgresRecoveryAction | Unset
        if isinstance(_scheduled_action, Unset):
            scheduled_action = UNSET
        else:
            scheduled_action = ManagedPostgresRecoveryAction.from_dict(_scheduled_action)

        _last_success_at = d.pop("last_success_at", UNSET)
        last_success_at: datetime.datetime | Unset
        if isinstance(_last_success_at, Unset):
            last_success_at = UNSET
        else:
            last_success_at = datetime.datetime.fromisoformat(_last_success_at)

        _resolved_at = d.pop("resolved_at", UNSET)
        resolved_at: datetime.datetime | Unset
        if isinstance(_resolved_at, Unset):
            resolved_at = UNSET
        else:
            resolved_at = datetime.datetime.fromisoformat(_resolved_at)

        _resolution = d.pop("resolution", UNSET)
        resolution: ManagedPostgresRecoveryAlertResolution | Unset
        if isinstance(_resolution, Unset):
            resolution = UNSET
        else:
            resolution = check_managed_postgres_recovery_alert_resolution(_resolution)

        managed_postgres_recovery_alert = cls(
            alert_id=alert_id,
            condition=condition,
            code=code,
            next_action=next_action,
            opened_at=opened_at,
            email_status=email_status,
            run_id=run_id,
            archive_id=archive_id,
            scheduled_checks=scheduled_checks,
            schedule_revision=schedule_revision,
            failed_check_names=failed_check_names,
            action=action,
            scheduled_action=scheduled_action,
            last_success_at=last_success_at,
            resolved_at=resolved_at,
            resolution=resolution,
        )

        managed_postgres_recovery_alert.additional_properties = d
        return managed_postgres_recovery_alert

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
