from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_promotion_recovery_database_status import (
    ProjectPromotionRecoveryDatabaseStatus,
    check_project_promotion_recovery_database_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.managed_postgres_backup_check import ManagedPostgresBackupCheck
    from ..models.managed_postgres_recovery_action import ManagedPostgresRecoveryAction
    from ..models.project_promotion_recovery_binding import ProjectPromotionRecoveryBinding


T = TypeVar("T", bound="ProjectPromotionRecoveryDatabase")


@_attrs_define
class ProjectPromotionRecoveryDatabase:
    """The recovery evidence available for a database used by the promotion."""

    database_id: UUID
    name: str
    status: ProjectPromotionRecoveryDatabaseStatus
    code: str
    needs_attention: bool
    bindings: list[ProjectPromotionRecoveryBinding]
    latest_run_id: UUID | Unset = UNSET
    last_passing_at: datetime.datetime | Unset = UNSET
    action: ManagedPostgresRecoveryAction | Unset = UNSET
    """Read-only CLI follow-up scoped to the database and organization."""
    backup_check: ManagedPostgresBackupCheck | Unset = UNSET
    """Recorded portable backup freshness evidence for the latest delivery."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        database_id = str(self.database_id)

        name = self.name

        status: str = self.status

        code = self.code

        needs_attention = self.needs_attention

        bindings = []
        for bindings_item_data in self.bindings:
            bindings_item = bindings_item_data.to_dict()
            bindings.append(bindings_item)

        latest_run_id: str | Unset = UNSET
        if not isinstance(self.latest_run_id, Unset):
            latest_run_id = str(self.latest_run_id)

        last_passing_at: str | Unset = UNSET
        if not isinstance(self.last_passing_at, Unset):
            last_passing_at = self.last_passing_at.isoformat()

        action: dict[str, Any] | Unset = UNSET
        if not isinstance(self.action, Unset):
            action = self.action.to_dict()

        backup_check: dict[str, Any] | Unset = UNSET
        if not isinstance(self.backup_check, Unset):
            backup_check = self.backup_check.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "database_id": database_id,
                "name": name,
                "status": status,
                "code": code,
                "needs_attention": needs_attention,
                "bindings": bindings,
            }
        )
        if latest_run_id is not UNSET:
            field_dict["latest_run_id"] = latest_run_id
        if last_passing_at is not UNSET:
            field_dict["last_passing_at"] = last_passing_at
        if action is not UNSET:
            field_dict["action"] = action
        if backup_check is not UNSET:
            field_dict["backup_check"] = backup_check

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.managed_postgres_backup_check import ManagedPostgresBackupCheck
        from ..models.managed_postgres_recovery_action import ManagedPostgresRecoveryAction
        from ..models.project_promotion_recovery_binding import ProjectPromotionRecoveryBinding

        d = dict(src_dict)
        database_id = UUID(d.pop("database_id"))

        name = d.pop("name")

        status = check_project_promotion_recovery_database_status(d.pop("status"))

        code = d.pop("code")

        needs_attention = d.pop("needs_attention")

        bindings = []
        _bindings = d.pop("bindings")
        for bindings_item_data in _bindings:
            bindings_item = ProjectPromotionRecoveryBinding.from_dict(bindings_item_data)

            bindings.append(bindings_item)

        _latest_run_id = d.pop("latest_run_id", UNSET)
        latest_run_id: UUID | Unset
        if isinstance(_latest_run_id, Unset):
            latest_run_id = UNSET
        else:
            latest_run_id = UUID(_latest_run_id)

        _last_passing_at = d.pop("last_passing_at", UNSET)
        last_passing_at: datetime.datetime | Unset
        if isinstance(_last_passing_at, Unset):
            last_passing_at = UNSET
        else:
            last_passing_at = datetime.datetime.fromisoformat(_last_passing_at)

        _action = d.pop("action", UNSET)
        action: ManagedPostgresRecoveryAction | Unset
        if isinstance(_action, Unset):
            action = UNSET
        else:
            action = ManagedPostgresRecoveryAction.from_dict(_action)

        _backup_check = d.pop("backup_check", UNSET)
        backup_check: ManagedPostgresBackupCheck | Unset
        if isinstance(_backup_check, Unset):
            backup_check = UNSET
        else:
            backup_check = ManagedPostgresBackupCheck.from_dict(_backup_check)

        project_promotion_recovery_database = cls(
            database_id=database_id,
            name=name,
            status=status,
            code=code,
            needs_attention=needs_attention,
            bindings=bindings,
            latest_run_id=latest_run_id,
            last_passing_at=last_passing_at,
            action=action,
            backup_check=backup_check,
        )

        project_promotion_recovery_database.additional_properties = d
        return project_promotion_recovery_database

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
