from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.managed_postgres_recovery_backup_state import (
    ManagedPostgresRecoveryBackupState,
    check_managed_postgres_recovery_backup_state,
)
from ..models.managed_postgres_recovery_backup_verification_blocker import (
    ManagedPostgresRecoveryBackupVerificationBlocker,
    check_managed_postgres_recovery_backup_verification_blocker,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.managed_postgres_backup_verification import ManagedPostgresBackupVerification
    from ..models.managed_postgres_recovery_action import ManagedPostgresRecoveryAction


T = TypeVar("T", bound="ManagedPostgresRecoveryBackup")


@_attrs_define
class ManagedPostgresRecoveryBackup:
    """Recorded portable backup delivery and verification evidence for databases with a schedule or retained verification
    history. Included when native PostgreSQL operations are enabled.

    """

    state: ManagedPostgresRecoveryBackupState
    verified_latest: bool
    """Whether a passing receipt covers the current delivery."""
    last_delivered_at: datetime.datetime | Unset = UNSET
    latest_archive_id: UUID | Unset = UNSET
    verify_after_delivery: bool | Unset = UNSET
    """Automatic verification is enabled for new deliveries."""
    verification_pending: bool | Unset = UNSET
    """The latest delivery is queued for automatic verification."""
    verification_blocker: ManagedPostgresRecoveryBackupVerificationBlocker | Unset = UNSET
    """Why the queued delivery is waiting."""
    latest_run: ManagedPostgresBackupVerification | Unset = UNSET
    """A receipt for one scheduled backup. A passing receipt includes confirmed target cleanup."""
    failed_run: ManagedPostgresBackupVerification | Unset = UNSET
    """A receipt for one scheduled backup. A passing receipt includes confirmed target cleanup."""
    last_passed: ManagedPostgresBackupVerification | Unset = UNSET
    """A receipt for one scheduled backup. A passing receipt includes confirmed target cleanup."""
    action: ManagedPostgresRecoveryAction | Unset = UNSET
    """Read-only CLI follow-up scoped to the database and organization."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        state: str = self.state

        verified_latest = self.verified_latest

        last_delivered_at: str | Unset = UNSET
        if not isinstance(self.last_delivered_at, Unset):
            last_delivered_at = self.last_delivered_at.isoformat()

        latest_archive_id: str | Unset = UNSET
        if not isinstance(self.latest_archive_id, Unset):
            latest_archive_id = str(self.latest_archive_id)

        verify_after_delivery = self.verify_after_delivery

        verification_pending = self.verification_pending

        verification_blocker: str | Unset = UNSET
        if not isinstance(self.verification_blocker, Unset):
            verification_blocker = self.verification_blocker

        latest_run: dict[str, Any] | Unset = UNSET
        if not isinstance(self.latest_run, Unset):
            latest_run = self.latest_run.to_dict()

        failed_run: dict[str, Any] | Unset = UNSET
        if not isinstance(self.failed_run, Unset):
            failed_run = self.failed_run.to_dict()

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
                "state": state,
                "verified_latest": verified_latest,
            }
        )
        if last_delivered_at is not UNSET:
            field_dict["last_delivered_at"] = last_delivered_at
        if latest_archive_id is not UNSET:
            field_dict["latest_archive_id"] = latest_archive_id
        if verify_after_delivery is not UNSET:
            field_dict["verify_after_delivery"] = verify_after_delivery
        if verification_pending is not UNSET:
            field_dict["verification_pending"] = verification_pending
        if verification_blocker is not UNSET:
            field_dict["verification_blocker"] = verification_blocker
        if latest_run is not UNSET:
            field_dict["latest_run"] = latest_run
        if failed_run is not UNSET:
            field_dict["failed_run"] = failed_run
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
        state = check_managed_postgres_recovery_backup_state(d.pop("state"))

        verified_latest = d.pop("verified_latest")

        _last_delivered_at = d.pop("last_delivered_at", UNSET)
        last_delivered_at: datetime.datetime | Unset
        if isinstance(_last_delivered_at, Unset):
            last_delivered_at = UNSET
        else:
            last_delivered_at = datetime.datetime.fromisoformat(_last_delivered_at)

        _latest_archive_id = d.pop("latest_archive_id", UNSET)
        latest_archive_id: UUID | Unset
        if isinstance(_latest_archive_id, Unset):
            latest_archive_id = UNSET
        else:
            latest_archive_id = UUID(_latest_archive_id)

        verify_after_delivery = d.pop("verify_after_delivery", UNSET)

        verification_pending = d.pop("verification_pending", UNSET)

        _verification_blocker = d.pop("verification_blocker", UNSET)
        verification_blocker: ManagedPostgresRecoveryBackupVerificationBlocker | Unset
        if isinstance(_verification_blocker, Unset):
            verification_blocker = UNSET
        else:
            verification_blocker = check_managed_postgres_recovery_backup_verification_blocker(_verification_blocker)

        _latest_run = d.pop("latest_run", UNSET)
        latest_run: ManagedPostgresBackupVerification | Unset
        if isinstance(_latest_run, Unset):
            latest_run = UNSET
        else:
            latest_run = ManagedPostgresBackupVerification.from_dict(_latest_run)

        _failed_run = d.pop("failed_run", UNSET)
        failed_run: ManagedPostgresBackupVerification | Unset
        if isinstance(_failed_run, Unset):
            failed_run = UNSET
        else:
            failed_run = ManagedPostgresBackupVerification.from_dict(_failed_run)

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

        managed_postgres_recovery_backup = cls(
            state=state,
            verified_latest=verified_latest,
            last_delivered_at=last_delivered_at,
            latest_archive_id=latest_archive_id,
            verify_after_delivery=verify_after_delivery,
            verification_pending=verification_pending,
            verification_blocker=verification_blocker,
            latest_run=latest_run,
            failed_run=failed_run,
            last_passed=last_passed,
            action=action,
        )

        managed_postgres_recovery_backup.additional_properties = d
        return managed_postgres_recovery_backup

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
