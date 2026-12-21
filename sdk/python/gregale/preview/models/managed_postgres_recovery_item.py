from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.managed_postgres_recovery_item_status import (
    ManagedPostgresRecoveryItemStatus,
    check_managed_postgres_recovery_item_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.managed_postgres_recovery_alert import ManagedPostgresRecoveryAlert
    from ..models.managed_postgres_recovery_alert_policy import ManagedPostgresRecoveryAlertPolicy
    from ..models.managed_postgres_recovery_backup import ManagedPostgresRecoveryBackup
    from ..models.managed_postgres_recovery_schedule import ManagedPostgresRecoverySchedule
    from ..models.managed_postgres_restore_drill_check import ManagedPostgresRestoreDrillCheck


T = TypeVar("T", bound="ManagedPostgresRecoveryItem")


@_attrs_define
class ManagedPostgresRecoveryItem:
    """A database recovery verdict with drill evidence, alerts and portable backup status."""

    database_id: UUID
    name: str
    database_state: str
    needs_attention: bool
    status: ManagedPostgresRecoveryItemStatus
    code: str
    next_action: str
    evidence: ManagedPostgresRestoreDrillCheck | Unset = UNSET
    """Freshness verdict for the latest attempt on the current source data identity."""
    scheduled_evidence: ManagedPostgresRestoreDrillCheck | Unset = UNSET
    """Freshness verdict for the latest attempt on the current source data identity."""
    scheduled_grace_until: datetime.datetime | Unset = UNSET
    """End of the grace period for an active schedule revision awaiting its first result."""
    portable_backup: ManagedPostgresRecoveryBackup | Unset = UNSET
    """Recorded portable backup delivery and verification evidence for databases with a schedule or retained
    verification history. Included when native PostgreSQL operations are enabled."""
    schedule: ManagedPostgresRecoverySchedule | Unset = UNSET
    """The next scheduled recovery drill and any blocker that delays it."""
    alert_policy: ManagedPostgresRecoveryAlertPolicy | Unset = UNSET
    """Evidence requirements, freshness, schedule-blocker and portable backup thresholds for recovery alerts."""
    alerts: list[ManagedPostgresRecoveryAlert] | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        database_id = str(self.database_id)

        name = self.name

        database_state = self.database_state

        needs_attention = self.needs_attention

        status: str = self.status

        code = self.code

        next_action = self.next_action

        evidence: dict[str, Any] | Unset = UNSET
        if not isinstance(self.evidence, Unset):
            evidence = self.evidence.to_dict()

        scheduled_evidence: dict[str, Any] | Unset = UNSET
        if not isinstance(self.scheduled_evidence, Unset):
            scheduled_evidence = self.scheduled_evidence.to_dict()

        scheduled_grace_until: str | Unset = UNSET
        if not isinstance(self.scheduled_grace_until, Unset):
            scheduled_grace_until = self.scheduled_grace_until.isoformat()

        portable_backup: dict[str, Any] | Unset = UNSET
        if not isinstance(self.portable_backup, Unset):
            portable_backup = self.portable_backup.to_dict()

        schedule: dict[str, Any] | Unset = UNSET
        if not isinstance(self.schedule, Unset):
            schedule = self.schedule.to_dict()

        alert_policy: dict[str, Any] | Unset = UNSET
        if not isinstance(self.alert_policy, Unset):
            alert_policy = self.alert_policy.to_dict()

        alerts: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.alerts, Unset):
            alerts = []
            for alerts_item_data in self.alerts:
                alerts_item = alerts_item_data.to_dict()
                alerts.append(alerts_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "database_id": database_id,
                "name": name,
                "database_state": database_state,
                "needs_attention": needs_attention,
                "status": status,
                "code": code,
                "next_action": next_action,
            }
        )
        if evidence is not UNSET:
            field_dict["evidence"] = evidence
        if scheduled_evidence is not UNSET:
            field_dict["scheduled_evidence"] = scheduled_evidence
        if scheduled_grace_until is not UNSET:
            field_dict["scheduled_grace_until"] = scheduled_grace_until
        if portable_backup is not UNSET:
            field_dict["portable_backup"] = portable_backup
        if schedule is not UNSET:
            field_dict["schedule"] = schedule
        if alert_policy is not UNSET:
            field_dict["alert_policy"] = alert_policy
        if alerts is not UNSET:
            field_dict["alerts"] = alerts

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.managed_postgres_recovery_alert import ManagedPostgresRecoveryAlert
        from ..models.managed_postgres_recovery_alert_policy import ManagedPostgresRecoveryAlertPolicy
        from ..models.managed_postgres_recovery_backup import ManagedPostgresRecoveryBackup
        from ..models.managed_postgres_recovery_schedule import ManagedPostgresRecoverySchedule
        from ..models.managed_postgres_restore_drill_check import ManagedPostgresRestoreDrillCheck

        d = dict(src_dict)
        database_id = UUID(d.pop("database_id"))

        name = d.pop("name")

        database_state = d.pop("database_state")

        needs_attention = d.pop("needs_attention")

        status = check_managed_postgres_recovery_item_status(d.pop("status"))

        code = d.pop("code")

        next_action = d.pop("next_action")

        _evidence = d.pop("evidence", UNSET)
        evidence: ManagedPostgresRestoreDrillCheck | Unset
        if isinstance(_evidence, Unset):
            evidence = UNSET
        else:
            evidence = ManagedPostgresRestoreDrillCheck.from_dict(_evidence)

        _scheduled_evidence = d.pop("scheduled_evidence", UNSET)
        scheduled_evidence: ManagedPostgresRestoreDrillCheck | Unset
        if isinstance(_scheduled_evidence, Unset):
            scheduled_evidence = UNSET
        else:
            scheduled_evidence = ManagedPostgresRestoreDrillCheck.from_dict(_scheduled_evidence)

        _scheduled_grace_until = d.pop("scheduled_grace_until", UNSET)
        scheduled_grace_until: datetime.datetime | Unset
        if isinstance(_scheduled_grace_until, Unset):
            scheduled_grace_until = UNSET
        else:
            scheduled_grace_until = datetime.datetime.fromisoformat(_scheduled_grace_until)

        _portable_backup = d.pop("portable_backup", UNSET)
        portable_backup: ManagedPostgresRecoveryBackup | Unset
        if isinstance(_portable_backup, Unset):
            portable_backup = UNSET
        else:
            portable_backup = ManagedPostgresRecoveryBackup.from_dict(_portable_backup)

        _schedule = d.pop("schedule", UNSET)
        schedule: ManagedPostgresRecoverySchedule | Unset
        if isinstance(_schedule, Unset):
            schedule = UNSET
        else:
            schedule = ManagedPostgresRecoverySchedule.from_dict(_schedule)

        _alert_policy = d.pop("alert_policy", UNSET)
        alert_policy: ManagedPostgresRecoveryAlertPolicy | Unset
        if isinstance(_alert_policy, Unset):
            alert_policy = UNSET
        else:
            alert_policy = ManagedPostgresRecoveryAlertPolicy.from_dict(_alert_policy)

        _alerts = d.pop("alerts", UNSET)
        alerts: list[ManagedPostgresRecoveryAlert] | Unset = UNSET
        if _alerts is not UNSET:
            alerts = []
            for alerts_item_data in _alerts:
                alerts_item = ManagedPostgresRecoveryAlert.from_dict(alerts_item_data)

                alerts.append(alerts_item)

        managed_postgres_recovery_item = cls(
            database_id=database_id,
            name=name,
            database_state=database_state,
            needs_attention=needs_attention,
            status=status,
            code=code,
            next_action=next_action,
            evidence=evidence,
            scheduled_evidence=scheduled_evidence,
            scheduled_grace_until=scheduled_grace_until,
            portable_backup=portable_backup,
            schedule=schedule,
            alert_policy=alert_policy,
            alerts=alerts,
        )

        managed_postgres_recovery_item.additional_properties = d
        return managed_postgres_recovery_item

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
