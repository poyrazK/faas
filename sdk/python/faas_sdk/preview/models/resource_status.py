from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.resource_status_kind import ResourceStatusKind, check_resource_status_kind
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.condition import Condition
    from ..models.event_loss_promotion_report import EventLossPromotionReport
    from ..models.managed_postgres_backup_status import ManagedPostgresBackupStatus
    from ..models.managed_postgres_maintenance_status import ManagedPostgresMaintenanceStatus
    from ..models.managed_postgres_replica_status import ManagedPostgresReplicaStatus
    from ..models.managed_postgres_storage_status import ManagedPostgresStorageStatus
    from ..models.release_event_execution_watch import ReleaseEventExecutionWatch
    from ..models.release_event_handler_check import ReleaseEventHandlerCheck
    from ..models.release_event_loss_watch import ReleaseEventLossWatch
    from ..models.release_event_recovery_status import ReleaseEventRecoveryStatus


T = TypeVar("T", bound="ResourceStatus")


@_attrs_define
class ResourceStatus:
    """A resource's status subresource: conditions derived when read, never stored."""

    kind: ResourceStatusKind
    name: str
    """The app slug, deployment ID, database name, domain, cron ID or job run ID."""
    observed_at: datetime.datetime
    """When the evidence behind the conditions was read."""
    conditions: list[Condition]
    event_loss_promotion: EventLossPromotionReport | Unset = UNSET
    """Retained-event evidence and the gate decision for a production promotion."""
    event_loss_watch: ReleaseEventLossWatch | Unset = UNSET
    """Observed event routing losses after production cutover."""
    event_execution_watch: ReleaseEventExecutionWatch | Unset = UNSET
    """Confirmed outcomes for original event deliveries after a production cutover."""
    event_handler_check: ReleaseEventHandlerCheck | Unset = UNSET
    """Status and results of a contained handler check for a release candidate."""
    event_recovery: ReleaseEventRecoveryStatus | Unset = UNSET
    """Newest retained event recovery jobs for the release, including approved routing incident backfills."""
    storage: ManagedPostgresStorageStatus | Unset = UNSET
    """Storage allocation and latest filesystem observations for a native PostgreSQL database."""
    maintenance: ManagedPostgresMaintenanceStatus | Unset = UNSET
    """Configured maintenance window and the current database refresh status."""
    backup: ManagedPostgresBackupStatus | Unset = UNSET
    """Configured point-in-time restore retention and recorded backup and restore evidence for a native PostgreSQL
    database."""
    replica: ManagedPostgresReplicaStatus | Unset = UNSET
    """Standby health sampled without waking a native production database."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        kind: str = self.kind

        name = self.name

        observed_at = self.observed_at.isoformat()

        conditions = []
        for conditions_item_data in self.conditions:
            conditions_item = conditions_item_data.to_dict()
            conditions.append(conditions_item)

        event_loss_promotion: dict[str, Any] | Unset = UNSET
        if not isinstance(self.event_loss_promotion, Unset):
            event_loss_promotion = self.event_loss_promotion.to_dict()

        event_loss_watch: dict[str, Any] | Unset = UNSET
        if not isinstance(self.event_loss_watch, Unset):
            event_loss_watch = self.event_loss_watch.to_dict()

        event_execution_watch: dict[str, Any] | Unset = UNSET
        if not isinstance(self.event_execution_watch, Unset):
            event_execution_watch = self.event_execution_watch.to_dict()

        event_handler_check: dict[str, Any] | Unset = UNSET
        if not isinstance(self.event_handler_check, Unset):
            event_handler_check = self.event_handler_check.to_dict()

        event_recovery: dict[str, Any] | Unset = UNSET
        if not isinstance(self.event_recovery, Unset):
            event_recovery = self.event_recovery.to_dict()

        storage: dict[str, Any] | Unset = UNSET
        if not isinstance(self.storage, Unset):
            storage = self.storage.to_dict()

        maintenance: dict[str, Any] | Unset = UNSET
        if not isinstance(self.maintenance, Unset):
            maintenance = self.maintenance.to_dict()

        backup: dict[str, Any] | Unset = UNSET
        if not isinstance(self.backup, Unset):
            backup = self.backup.to_dict()

        replica: dict[str, Any] | Unset = UNSET
        if not isinstance(self.replica, Unset):
            replica = self.replica.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "kind": kind,
                "name": name,
                "observed_at": observed_at,
                "conditions": conditions,
            }
        )
        if event_loss_promotion is not UNSET:
            field_dict["event_loss_promotion"] = event_loss_promotion
        if event_loss_watch is not UNSET:
            field_dict["event_loss_watch"] = event_loss_watch
        if event_execution_watch is not UNSET:
            field_dict["event_execution_watch"] = event_execution_watch
        if event_handler_check is not UNSET:
            field_dict["event_handler_check"] = event_handler_check
        if event_recovery is not UNSET:
            field_dict["event_recovery"] = event_recovery
        if storage is not UNSET:
            field_dict["storage"] = storage
        if maintenance is not UNSET:
            field_dict["maintenance"] = maintenance
        if backup is not UNSET:
            field_dict["backup"] = backup
        if replica is not UNSET:
            field_dict["replica"] = replica

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.condition import Condition
        from ..models.event_loss_promotion_report import EventLossPromotionReport
        from ..models.managed_postgres_backup_status import ManagedPostgresBackupStatus
        from ..models.managed_postgres_maintenance_status import ManagedPostgresMaintenanceStatus
        from ..models.managed_postgres_replica_status import ManagedPostgresReplicaStatus
        from ..models.managed_postgres_storage_status import ManagedPostgresStorageStatus
        from ..models.release_event_execution_watch import ReleaseEventExecutionWatch
        from ..models.release_event_handler_check import ReleaseEventHandlerCheck
        from ..models.release_event_loss_watch import ReleaseEventLossWatch
        from ..models.release_event_recovery_status import ReleaseEventRecoveryStatus

        d = dict(src_dict)
        kind = check_resource_status_kind(d.pop("kind"))

        name = d.pop("name")

        observed_at = datetime.datetime.fromisoformat(d.pop("observed_at"))

        conditions = []
        _conditions = d.pop("conditions")
        for conditions_item_data in _conditions:
            conditions_item = Condition.from_dict(conditions_item_data)

            conditions.append(conditions_item)

        _event_loss_promotion = d.pop("event_loss_promotion", UNSET)
        event_loss_promotion: EventLossPromotionReport | Unset
        if isinstance(_event_loss_promotion, Unset):
            event_loss_promotion = UNSET
        else:
            event_loss_promotion = EventLossPromotionReport.from_dict(_event_loss_promotion)

        _event_loss_watch = d.pop("event_loss_watch", UNSET)
        event_loss_watch: ReleaseEventLossWatch | Unset
        if isinstance(_event_loss_watch, Unset):
            event_loss_watch = UNSET
        else:
            event_loss_watch = ReleaseEventLossWatch.from_dict(_event_loss_watch)

        _event_execution_watch = d.pop("event_execution_watch", UNSET)
        event_execution_watch: ReleaseEventExecutionWatch | Unset
        if isinstance(_event_execution_watch, Unset):
            event_execution_watch = UNSET
        else:
            event_execution_watch = ReleaseEventExecutionWatch.from_dict(_event_execution_watch)

        _event_handler_check = d.pop("event_handler_check", UNSET)
        event_handler_check: ReleaseEventHandlerCheck | Unset
        if isinstance(_event_handler_check, Unset):
            event_handler_check = UNSET
        else:
            event_handler_check = ReleaseEventHandlerCheck.from_dict(_event_handler_check)

        _event_recovery = d.pop("event_recovery", UNSET)
        event_recovery: ReleaseEventRecoveryStatus | Unset
        if isinstance(_event_recovery, Unset):
            event_recovery = UNSET
        else:
            event_recovery = ReleaseEventRecoveryStatus.from_dict(_event_recovery)

        _storage = d.pop("storage", UNSET)
        storage: ManagedPostgresStorageStatus | Unset
        if isinstance(_storage, Unset):
            storage = UNSET
        else:
            storage = ManagedPostgresStorageStatus.from_dict(_storage)

        _maintenance = d.pop("maintenance", UNSET)
        maintenance: ManagedPostgresMaintenanceStatus | Unset
        if isinstance(_maintenance, Unset):
            maintenance = UNSET
        else:
            maintenance = ManagedPostgresMaintenanceStatus.from_dict(_maintenance)

        _backup = d.pop("backup", UNSET)
        backup: ManagedPostgresBackupStatus | Unset
        if isinstance(_backup, Unset):
            backup = UNSET
        else:
            backup = ManagedPostgresBackupStatus.from_dict(_backup)

        _replica = d.pop("replica", UNSET)
        replica: ManagedPostgresReplicaStatus | Unset
        if isinstance(_replica, Unset):
            replica = UNSET
        else:
            replica = ManagedPostgresReplicaStatus.from_dict(_replica)

        resource_status = cls(
            kind=kind,
            name=name,
            observed_at=observed_at,
            conditions=conditions,
            event_loss_promotion=event_loss_promotion,
            event_loss_watch=event_loss_watch,
            event_execution_watch=event_execution_watch,
            event_handler_check=event_handler_check,
            event_recovery=event_recovery,
            storage=storage,
            maintenance=maintenance,
            backup=backup,
            replica=replica,
        )

        resource_status.additional_properties = d
        return resource_status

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
