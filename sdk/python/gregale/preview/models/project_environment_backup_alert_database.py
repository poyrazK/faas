from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.managed_postgres_recovery_action import ManagedPostgresRecoveryAction
    from ..models.project_promotion_recovery_binding import ProjectPromotionRecoveryBinding


T = TypeVar("T", bound="ProjectEnvironmentBackupAlertDatabase")


@_attrs_define
class ProjectEnvironmentBackupAlertDatabase:
    """The database evidence that contributed to an environment backup alert."""

    database_id: UUID
    archive_id: UUID
    run_id: UUID
    fresh_until: datetime.datetime
    bindings: list[ProjectPromotionRecoveryBinding]
    action: ManagedPostgresRecoveryAction
    """Read-only CLI follow-up scoped to the database and organization."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        database_id = str(self.database_id)

        archive_id = str(self.archive_id)

        run_id = str(self.run_id)

        fresh_until = self.fresh_until.isoformat()

        bindings = []
        for bindings_item_data in self.bindings:
            bindings_item = bindings_item_data.to_dict()
            bindings.append(bindings_item)

        action = self.action.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "database_id": database_id,
                "archive_id": archive_id,
                "run_id": run_id,
                "fresh_until": fresh_until,
                "bindings": bindings,
                "action": action,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.managed_postgres_recovery_action import ManagedPostgresRecoveryAction
        from ..models.project_promotion_recovery_binding import ProjectPromotionRecoveryBinding

        d = dict(src_dict)
        database_id = UUID(d.pop("database_id"))

        archive_id = UUID(d.pop("archive_id"))

        run_id = UUID(d.pop("run_id"))

        fresh_until = datetime.datetime.fromisoformat(d.pop("fresh_until"))

        bindings = []
        _bindings = d.pop("bindings")
        for bindings_item_data in _bindings:
            bindings_item = ProjectPromotionRecoveryBinding.from_dict(bindings_item_data)

            bindings.append(bindings_item)

        action = ManagedPostgresRecoveryAction.from_dict(d.pop("action"))

        project_environment_backup_alert_database = cls(
            database_id=database_id,
            archive_id=archive_id,
            run_id=run_id,
            fresh_until=fresh_until,
            bindings=bindings,
            action=action,
        )

        project_environment_backup_alert_database.additional_properties = d
        return project_environment_backup_alert_database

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
