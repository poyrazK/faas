from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.managed_postgres_restore_drill_schedule_billing import (
    ManagedPostgresRestoreDrillScheduleBilling,
    check_managed_postgres_restore_drill_schedule_billing,
)
from ..models.managed_postgres_restore_drill_schedule_status import (
    ManagedPostgresRestoreDrillScheduleStatus,
    check_managed_postgres_restore_drill_schedule_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.managed_postgres_restore_drill_run import ManagedPostgresRestoreDrillRun
    from ..models.managed_postgres_restore_drill_schedule_update_preview import (
        ManagedPostgresRestoreDrillScheduleUpdatePreview,
    )
    from ..models.managed_postgres_restore_drill_schedule_verification import (
        ManagedPostgresRestoreDrillScheduleVerification,
    )


T = TypeVar("T", bound="ManagedPostgresRestoreDrillSchedule")


@_attrs_define
class ManagedPostgresRestoreDrillSchedule:
    """The recurring drill configuration, next slot and latest successful check."""

    source_database_id: UUID
    enabled: bool
    status: ManagedPostgresRestoreDrillScheduleStatus
    code: str
    next_action: str
    billing: ManagedPostgresRestoreDrillScheduleBilling
    every_seconds: int | Unset = UNSET
    expect_table: str | Unset = UNSET
    next_due_at: datetime.datetime | Unset = UNSET
    retry_at: datetime.datetime | Unset = UNSET
    last_run_id: UUID | Unset = UNSET
    last_success: ManagedPostgresRestoreDrillRun | Unset = UNSET
    """Recorded progress and outcome of one restore drill."""
    schedule_revision: UUID | Unset = UNSET
    """Current configuration revision of the enabled schedule."""
    check_names: list[str] | Unset = UNSET
    """Names of the configured row checks in request order."""
    last_scheduled_attempt: ManagedPostgresRestoreDrillRun | Unset = UNSET
    """Recorded progress and outcome of one restore drill."""
    update_preview: ManagedPostgresRestoreDrillScheduleUpdatePreview | Unset = UNSET
    """Proposed configuration and exact CLI arguments for applying a partial schedule update."""
    update_verification: ManagedPostgresRestoreDrillScheduleVerification | Unset = UNSET
    """Follow-up commands after changing a schedule with replacement checks."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        source_database_id = str(self.source_database_id)

        enabled = self.enabled

        status: str = self.status

        code = self.code

        next_action = self.next_action

        billing: str = self.billing

        every_seconds = self.every_seconds

        expect_table = self.expect_table

        next_due_at: str | Unset = UNSET
        if not isinstance(self.next_due_at, Unset):
            next_due_at = self.next_due_at.isoformat()

        retry_at: str | Unset = UNSET
        if not isinstance(self.retry_at, Unset):
            retry_at = self.retry_at.isoformat()

        last_run_id: str | Unset = UNSET
        if not isinstance(self.last_run_id, Unset):
            last_run_id = str(self.last_run_id)

        last_success: dict[str, Any] | Unset = UNSET
        if not isinstance(self.last_success, Unset):
            last_success = self.last_success.to_dict()

        schedule_revision: str | Unset = UNSET
        if not isinstance(self.schedule_revision, Unset):
            schedule_revision = str(self.schedule_revision)

        check_names: list[str] | Unset = UNSET
        if not isinstance(self.check_names, Unset):
            check_names = self.check_names

        last_scheduled_attempt: dict[str, Any] | Unset = UNSET
        if not isinstance(self.last_scheduled_attempt, Unset):
            last_scheduled_attempt = self.last_scheduled_attempt.to_dict()

        update_preview: dict[str, Any] | Unset = UNSET
        if not isinstance(self.update_preview, Unset):
            update_preview = self.update_preview.to_dict()

        update_verification: dict[str, Any] | Unset = UNSET
        if not isinstance(self.update_verification, Unset):
            update_verification = self.update_verification.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "source_database_id": source_database_id,
                "enabled": enabled,
                "status": status,
                "code": code,
                "next_action": next_action,
                "billing": billing,
            }
        )
        if every_seconds is not UNSET:
            field_dict["every_seconds"] = every_seconds
        if expect_table is not UNSET:
            field_dict["expect_table"] = expect_table
        if next_due_at is not UNSET:
            field_dict["next_due_at"] = next_due_at
        if retry_at is not UNSET:
            field_dict["retry_at"] = retry_at
        if last_run_id is not UNSET:
            field_dict["last_run_id"] = last_run_id
        if last_success is not UNSET:
            field_dict["last_success"] = last_success
        if schedule_revision is not UNSET:
            field_dict["schedule_revision"] = schedule_revision
        if check_names is not UNSET:
            field_dict["check_names"] = check_names
        if last_scheduled_attempt is not UNSET:
            field_dict["last_scheduled_attempt"] = last_scheduled_attempt
        if update_preview is not UNSET:
            field_dict["update_preview"] = update_preview
        if update_verification is not UNSET:
            field_dict["update_verification"] = update_verification

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.managed_postgres_restore_drill_run import ManagedPostgresRestoreDrillRun
        from ..models.managed_postgres_restore_drill_schedule_update_preview import (
            ManagedPostgresRestoreDrillScheduleUpdatePreview,
        )
        from ..models.managed_postgres_restore_drill_schedule_verification import (
            ManagedPostgresRestoreDrillScheduleVerification,
        )

        d = dict(src_dict)
        source_database_id = UUID(d.pop("source_database_id"))

        enabled = d.pop("enabled")

        status = check_managed_postgres_restore_drill_schedule_status(d.pop("status"))

        code = d.pop("code")

        next_action = d.pop("next_action")

        billing = check_managed_postgres_restore_drill_schedule_billing(d.pop("billing"))

        every_seconds = d.pop("every_seconds", UNSET)

        expect_table = d.pop("expect_table", UNSET)

        _next_due_at = d.pop("next_due_at", UNSET)
        next_due_at: datetime.datetime | Unset
        if isinstance(_next_due_at, Unset):
            next_due_at = UNSET
        else:
            next_due_at = datetime.datetime.fromisoformat(_next_due_at)

        _retry_at = d.pop("retry_at", UNSET)
        retry_at: datetime.datetime | Unset
        if isinstance(_retry_at, Unset):
            retry_at = UNSET
        else:
            retry_at = datetime.datetime.fromisoformat(_retry_at)

        _last_run_id = d.pop("last_run_id", UNSET)
        last_run_id: UUID | Unset
        if isinstance(_last_run_id, Unset):
            last_run_id = UNSET
        else:
            last_run_id = UUID(_last_run_id)

        _last_success = d.pop("last_success", UNSET)
        last_success: ManagedPostgresRestoreDrillRun | Unset
        if isinstance(_last_success, Unset):
            last_success = UNSET
        else:
            last_success = ManagedPostgresRestoreDrillRun.from_dict(_last_success)

        _schedule_revision = d.pop("schedule_revision", UNSET)
        schedule_revision: UUID | Unset
        if isinstance(_schedule_revision, Unset):
            schedule_revision = UNSET
        else:
            schedule_revision = UUID(_schedule_revision)

        check_names = cast(list[str], d.pop("check_names", UNSET))

        _last_scheduled_attempt = d.pop("last_scheduled_attempt", UNSET)
        last_scheduled_attempt: ManagedPostgresRestoreDrillRun | Unset
        if isinstance(_last_scheduled_attempt, Unset):
            last_scheduled_attempt = UNSET
        else:
            last_scheduled_attempt = ManagedPostgresRestoreDrillRun.from_dict(_last_scheduled_attempt)

        _update_preview = d.pop("update_preview", UNSET)
        update_preview: ManagedPostgresRestoreDrillScheduleUpdatePreview | Unset
        if isinstance(_update_preview, Unset):
            update_preview = UNSET
        else:
            update_preview = ManagedPostgresRestoreDrillScheduleUpdatePreview.from_dict(_update_preview)

        _update_verification = d.pop("update_verification", UNSET)
        update_verification: ManagedPostgresRestoreDrillScheduleVerification | Unset
        if isinstance(_update_verification, Unset):
            update_verification = UNSET
        else:
            update_verification = ManagedPostgresRestoreDrillScheduleVerification.from_dict(_update_verification)

        managed_postgres_restore_drill_schedule = cls(
            source_database_id=source_database_id,
            enabled=enabled,
            status=status,
            code=code,
            next_action=next_action,
            billing=billing,
            every_seconds=every_seconds,
            expect_table=expect_table,
            next_due_at=next_due_at,
            retry_at=retry_at,
            last_run_id=last_run_id,
            last_success=last_success,
            schedule_revision=schedule_revision,
            check_names=check_names,
            last_scheduled_attempt=last_scheduled_attempt,
            update_preview=update_preview,
            update_verification=update_verification,
        )

        managed_postgres_restore_drill_schedule.additional_properties = d
        return managed_postgres_restore_drill_schedule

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
