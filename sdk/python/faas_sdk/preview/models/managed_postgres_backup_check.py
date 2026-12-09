from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.managed_postgres_backup_check_status import (
    ManagedPostgresBackupCheckStatus,
    check_managed_postgres_backup_check_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.managed_postgres_backup_verification import ManagedPostgresBackupVerification
    from ..models.managed_postgres_recovery_action import ManagedPostgresRecoveryAction


T = TypeVar("T", bound="ManagedPostgresBackupCheck")


@_attrs_define
class ManagedPostgresBackupCheck:
    """Recorded portable backup freshness evidence for the latest delivery."""

    database_id: UUID
    passed: bool
    status: ManagedPostgresBackupCheckStatus
    code: str
    """Stable reason for the verdict."""
    detail: str
    evaluated_at: datetime.datetime
    max_age_seconds: float
    latest_archive_id: UUID | Unset = UNSET
    last_delivered_at: datetime.datetime | Unset = UNSET
    captured_at: datetime.datetime | Unset = UNSET
    """Original capture time from the passing receipt for this delivery."""
    checked_at: datetime.datetime | Unset = UNSET
    """SQL check time from that receipt."""
    archive_age_seconds: float | Unset = UNSET
    latest_run: ManagedPostgresBackupVerification | Unset = UNSET
    """A receipt for one scheduled backup. A passing receipt includes confirmed target cleanup."""
    last_passed: ManagedPostgresBackupVerification | Unset = UNSET
    """A receipt for one scheduled backup. A passing receipt includes confirmed target cleanup."""
    action: ManagedPostgresRecoveryAction | Unset = UNSET
    """Read-only CLI follow-up scoped to the database and organization."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        database_id = str(self.database_id)

        passed = self.passed

        status: str = self.status

        code = self.code

        detail = self.detail

        evaluated_at = self.evaluated_at.isoformat()

        max_age_seconds = self.max_age_seconds

        latest_archive_id: str | Unset = UNSET
        if not isinstance(self.latest_archive_id, Unset):
            latest_archive_id = str(self.latest_archive_id)

        last_delivered_at: str | Unset = UNSET
        if not isinstance(self.last_delivered_at, Unset):
            last_delivered_at = self.last_delivered_at.isoformat()

        captured_at: str | Unset = UNSET
        if not isinstance(self.captured_at, Unset):
            captured_at = self.captured_at.isoformat()

        checked_at: str | Unset = UNSET
        if not isinstance(self.checked_at, Unset):
            checked_at = self.checked_at.isoformat()

        archive_age_seconds = self.archive_age_seconds

        latest_run: dict[str, Any] | Unset = UNSET
        if not isinstance(self.latest_run, Unset):
            latest_run = self.latest_run.to_dict()

        last_passed: dict[str, Any] | Unset = UNSET
        if not isinstance(self.last_passed, Unset):
            last_passed = self.last_passed.to_dict()

        action: dict[str, Any] | Unset = UNSET
        if not isinstance(self.action, Unset):
            action = self.action.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "database_id": database_id,
                "passed": passed,
                "status": status,
                "code": code,
                "detail": detail,
                "evaluated_at": evaluated_at,
                "max_age_seconds": max_age_seconds,
            }
        )
        if latest_archive_id is not UNSET:
            field_dict["latest_archive_id"] = latest_archive_id
        if last_delivered_at is not UNSET:
            field_dict["last_delivered_at"] = last_delivered_at
        if captured_at is not UNSET:
            field_dict["captured_at"] = captured_at
        if checked_at is not UNSET:
            field_dict["checked_at"] = checked_at
        if archive_age_seconds is not UNSET:
            field_dict["archive_age_seconds"] = archive_age_seconds
        if latest_run is not UNSET:
            field_dict["latest_run"] = latest_run
        if last_passed is not UNSET:
            field_dict["last_passed"] = last_passed
        if action is not UNSET:
            field_dict["action"] = action

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.managed_postgres_backup_verification import ManagedPostgresBackupVerification
        from ..models.managed_postgres_recovery_action import ManagedPostgresRecoveryAction

        d = dict(src_dict)
        database_id = UUID(d.pop("database_id"))

        passed = d.pop("passed")

        status = check_managed_postgres_backup_check_status(d.pop("status"))

        code = d.pop("code")

        detail = d.pop("detail")

        evaluated_at = datetime.datetime.fromisoformat(d.pop("evaluated_at"))

        max_age_seconds = d.pop("max_age_seconds")

        _latest_archive_id = d.pop("latest_archive_id", UNSET)
        latest_archive_id: UUID | Unset
        if isinstance(_latest_archive_id, Unset):
            latest_archive_id = UNSET
        else:
            latest_archive_id = UUID(_latest_archive_id)

        _last_delivered_at = d.pop("last_delivered_at", UNSET)
        last_delivered_at: datetime.datetime | Unset
        if isinstance(_last_delivered_at, Unset):
            last_delivered_at = UNSET
        else:
            last_delivered_at = datetime.datetime.fromisoformat(_last_delivered_at)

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

        archive_age_seconds = d.pop("archive_age_seconds", UNSET)

        _latest_run = d.pop("latest_run", UNSET)
        latest_run: ManagedPostgresBackupVerification | Unset
        if isinstance(_latest_run, Unset):
            latest_run = UNSET
        else:
            latest_run = ManagedPostgresBackupVerification.from_dict(_latest_run)

        _last_passed = d.pop("last_passed", UNSET)
        last_passed: ManagedPostgresBackupVerification | Unset
        if isinstance(_last_passed, Unset):
            last_passed = UNSET
        else:
            last_passed = ManagedPostgresBackupVerification.from_dict(_last_passed)

        _action = d.pop("action", UNSET)
        action: ManagedPostgresRecoveryAction | Unset
        if isinstance(_action, Unset):
            action = UNSET
        else:
            action = ManagedPostgresRecoveryAction.from_dict(_action)

        managed_postgres_backup_check = cls(
            database_id=database_id,
            passed=passed,
            status=status,
            code=code,
            detail=detail,
            evaluated_at=evaluated_at,
            max_age_seconds=max_age_seconds,
            latest_archive_id=latest_archive_id,
            last_delivered_at=last_delivered_at,
            captured_at=captured_at,
            checked_at=checked_at,
            archive_age_seconds=archive_age_seconds,
            latest_run=latest_run,
            last_passed=last_passed,
            action=action,
        )

        managed_postgres_backup_check.additional_properties = d
        return managed_postgres_backup_check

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
