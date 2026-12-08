from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.managed_postgres_backup_refresh_state import (
    ManagedPostgresBackupRefreshState,
    check_managed_postgres_backup_refresh_state,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.managed_postgres_backup_verification import ManagedPostgresBackupVerification


T = TypeVar("T", bound="ManagedPostgresBackupRefresh")


@_attrs_define
class ManagedPostgresBackupRefresh:
    """Delivery and verification progress for one on-demand portable backup."""

    operation_id: UUID
    database_id: UUID
    state: ManagedPostgresBackupRefreshState
    created_at: datetime.datetime
    plan_digest: str | Unset = UNSET
    """Digest of the plan admitted for this operation."""
    delivered_at: datetime.datetime | Unset = UNSET
    finished_at: datetime.datetime | Unset = UNSET
    archive_id: UUID | Unset = UNSET
    """Exact archive published by this operation."""
    error_code: str | Unset = UNSET
    verification: ManagedPostgresBackupVerification | Unset = UNSET
    """A receipt for one scheduled backup. A passing receipt includes confirmed target cleanup."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        operation_id = str(self.operation_id)

        database_id = str(self.database_id)

        state: str = self.state

        created_at = self.created_at.isoformat()

        plan_digest = self.plan_digest

        delivered_at: str | Unset = UNSET
        if not isinstance(self.delivered_at, Unset):
            delivered_at = self.delivered_at.isoformat()

        finished_at: str | Unset = UNSET
        if not isinstance(self.finished_at, Unset):
            finished_at = self.finished_at.isoformat()

        archive_id: str | Unset = UNSET
        if not isinstance(self.archive_id, Unset):
            archive_id = str(self.archive_id)

        error_code = self.error_code

        verification: dict[str, Any] | Unset = UNSET
        if not isinstance(self.verification, Unset):
            verification = self.verification.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "operation_id": operation_id,
                "database_id": database_id,
                "state": state,
                "created_at": created_at,
            }
        )
        if plan_digest is not UNSET:
            field_dict["plan_digest"] = plan_digest
        if delivered_at is not UNSET:
            field_dict["delivered_at"] = delivered_at
        if finished_at is not UNSET:
            field_dict["finished_at"] = finished_at
        if archive_id is not UNSET:
            field_dict["archive_id"] = archive_id
        if error_code is not UNSET:
            field_dict["error_code"] = error_code
        if verification is not UNSET:
            field_dict["verification"] = verification

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.managed_postgres_backup_verification import ManagedPostgresBackupVerification

        d = dict(src_dict)
        operation_id = UUID(d.pop("operation_id"))

        database_id = UUID(d.pop("database_id"))

        state = check_managed_postgres_backup_refresh_state(d.pop("state"))

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        plan_digest = d.pop("plan_digest", UNSET)

        _delivered_at = d.pop("delivered_at", UNSET)
        delivered_at: datetime.datetime | Unset
        if isinstance(_delivered_at, Unset):
            delivered_at = UNSET
        else:
            delivered_at = datetime.datetime.fromisoformat(_delivered_at)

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

        error_code = d.pop("error_code", UNSET)

        _verification = d.pop("verification", UNSET)
        verification: ManagedPostgresBackupVerification | Unset
        if isinstance(_verification, Unset):
            verification = UNSET
        else:
            verification = ManagedPostgresBackupVerification.from_dict(_verification)

        managed_postgres_backup_refresh = cls(
            operation_id=operation_id,
            database_id=database_id,
            state=state,
            created_at=created_at,
            plan_digest=plan_digest,
            delivered_at=delivered_at,
            finished_at=finished_at,
            archive_id=archive_id,
            error_code=error_code,
            verification=verification,
        )

        managed_postgres_backup_refresh.additional_properties = d
        return managed_postgres_backup_refresh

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
