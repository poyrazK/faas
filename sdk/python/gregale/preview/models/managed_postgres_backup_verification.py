from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.managed_postgres_backup_verification_state import (
    ManagedPostgresBackupVerificationState,
    check_managed_postgres_backup_verification_state,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="ManagedPostgresBackupVerification")


@_attrs_define
class ManagedPostgresBackupVerification:
    """A receipt for one scheduled backup. A passing receipt includes confirmed target cleanup."""

    run_id: UUID
    database_id: UUID
    archive_id: UUID
    state: ManagedPostgresBackupVerificationState
    delivered_at: datetime.datetime
    created_at: datetime.datetime
    error_code: str | Unset = UNSET
    cleanup_code: str | Unset = UNSET
    captured_at: datetime.datetime | Unset = UNSET
    checked_at: datetime.datetime | Unset = UNSET
    finished_at: datetime.datetime | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        run_id = str(self.run_id)

        database_id = str(self.database_id)

        archive_id = str(self.archive_id)

        state: str = self.state

        delivered_at = self.delivered_at.isoformat()

        created_at = self.created_at.isoformat()

        error_code = self.error_code

        cleanup_code = self.cleanup_code

        captured_at: str | Unset = UNSET
        if not isinstance(self.captured_at, Unset):
            captured_at = self.captured_at.isoformat()

        checked_at: str | Unset = UNSET
        if not isinstance(self.checked_at, Unset):
            checked_at = self.checked_at.isoformat()

        finished_at: str | Unset = UNSET
        if not isinstance(self.finished_at, Unset):
            finished_at = self.finished_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "run_id": run_id,
                "database_id": database_id,
                "archive_id": archive_id,
                "state": state,
                "delivered_at": delivered_at,
                "created_at": created_at,
            }
        )
        if error_code is not UNSET:
            field_dict["error_code"] = error_code
        if cleanup_code is not UNSET:
            field_dict["cleanup_code"] = cleanup_code
        if captured_at is not UNSET:
            field_dict["captured_at"] = captured_at
        if checked_at is not UNSET:
            field_dict["checked_at"] = checked_at
        if finished_at is not UNSET:
            field_dict["finished_at"] = finished_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        run_id = UUID(d.pop("run_id"))

        database_id = UUID(d.pop("database_id"))

        archive_id = UUID(d.pop("archive_id"))

        state = check_managed_postgres_backup_verification_state(d.pop("state"))

        delivered_at = datetime.datetime.fromisoformat(d.pop("delivered_at"))

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        error_code = d.pop("error_code", UNSET)

        cleanup_code = d.pop("cleanup_code", UNSET)

        _captured_at = d.pop("captured_at", UNSET)
        captured_at: datetime.datetime | Unset
        if isinstance(_captured_at, Unset):
            captured_at = UNSET
        else:
            captured_at = datetime.datetime.fromisoformat(_captured_at)

        _checked_at = d.pop("checked_at", UNSET)
        checked_at: datetime.datetime | Unset
        if isinstance(_checked_at, Unset):
            checked_at = UNSET
        else:
            checked_at = datetime.datetime.fromisoformat(_checked_at)

        _finished_at = d.pop("finished_at", UNSET)
        finished_at: datetime.datetime | Unset
        if isinstance(_finished_at, Unset):
            finished_at = UNSET
        else:
            finished_at = datetime.datetime.fromisoformat(_finished_at)

        managed_postgres_backup_verification = cls(
            run_id=run_id,
            database_id=database_id,
            archive_id=archive_id,
            state=state,
            delivered_at=delivered_at,
            created_at=created_at,
            error_code=error_code,
            cleanup_code=cleanup_code,
            captured_at=captured_at,
            checked_at=checked_at,
            finished_at=finished_at,
        )

        managed_postgres_backup_verification.additional_properties = d
        return managed_postgres_backup_verification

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
