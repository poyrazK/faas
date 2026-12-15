from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.backup_schedule_pending_diagnostics_last_progress_code import (
    BackupSchedulePendingDiagnosticsLastProgressCode,
    check_backup_schedule_pending_diagnostics_last_progress_code,
)
from ..models.backup_schedule_pending_diagnostics_reason_code import (
    BackupSchedulePendingDiagnosticsReasonCode,
    check_backup_schedule_pending_diagnostics_reason_code,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.backup_schedule_pending_follow_up import BackupSchedulePendingFollowUp


T = TypeVar("T", bound="BackupSchedulePendingDiagnostics")


@_attrs_define
class BackupSchedulePendingDiagnostics:
    """Recorded phase timing and next read for a pending reviewed first backup."""

    reason_code: BackupSchedulePendingDiagnosticsReasonCode
    """Recorded blocker or progress. Evidence unavailable means the current source does not establish a more
    specific explanation."""
    observed_at: datetime.datetime
    follow_up: BackupSchedulePendingFollowUp
    """Exact read-only inspection for a pending reviewed backup."""
    phase_since: datetime.datetime | Unset = UNSET
    """Recorded start of the current first-run phase, when available."""
    phase_age_seconds: int | Unset = UNSET
    """Whole seconds from phase_since to observed_at."""
    last_progress_at: datetime.datetime | Unset = UNSET
    last_progress_code: BackupSchedulePendingDiagnosticsLastProgressCode | Unset = UNSET
    next_retry_at: datetime.datetime | Unset = UNSET
    """Recorded retry time of the matching delivery or verification."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        reason_code: str = self.reason_code

        observed_at = self.observed_at.isoformat()

        follow_up = self.follow_up.to_dict()

        phase_since: str | Unset = UNSET
        if not isinstance(self.phase_since, Unset):
            phase_since = self.phase_since.isoformat()

        phase_age_seconds = self.phase_age_seconds

        last_progress_at: str | Unset = UNSET
        if not isinstance(self.last_progress_at, Unset):
            last_progress_at = self.last_progress_at.isoformat()

        last_progress_code: str | Unset = UNSET
        if not isinstance(self.last_progress_code, Unset):
            last_progress_code = self.last_progress_code

        next_retry_at: str | Unset = UNSET
        if not isinstance(self.next_retry_at, Unset):
            next_retry_at = self.next_retry_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "reason_code": reason_code,
                "observed_at": observed_at,
                "follow_up": follow_up,
            }
        )
        if phase_since is not UNSET:
            field_dict["phase_since"] = phase_since
        if phase_age_seconds is not UNSET:
            field_dict["phase_age_seconds"] = phase_age_seconds
        if last_progress_at is not UNSET:
            field_dict["last_progress_at"] = last_progress_at
        if last_progress_code is not UNSET:
            field_dict["last_progress_code"] = last_progress_code
        if next_retry_at is not UNSET:
            field_dict["next_retry_at"] = next_retry_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.backup_schedule_pending_follow_up import BackupSchedulePendingFollowUp

        d = dict(src_dict)
        reason_code = check_backup_schedule_pending_diagnostics_reason_code(d.pop("reason_code"))

        observed_at = datetime.datetime.fromisoformat(d.pop("observed_at"))

        follow_up = BackupSchedulePendingFollowUp.from_dict(d.pop("follow_up"))

        _phase_since = d.pop("phase_since", UNSET)
        phase_since: datetime.datetime | Unset
        if isinstance(_phase_since, Unset):
            phase_since = UNSET
        else:
            phase_since = datetime.datetime.fromisoformat(_phase_since)

        phase_age_seconds = d.pop("phase_age_seconds", UNSET)

        _last_progress_at = d.pop("last_progress_at", UNSET)
        last_progress_at: datetime.datetime | Unset
        if isinstance(_last_progress_at, Unset):
            last_progress_at = UNSET
        else:
            last_progress_at = datetime.datetime.fromisoformat(_last_progress_at)

        _last_progress_code = d.pop("last_progress_code", UNSET)
        last_progress_code: BackupSchedulePendingDiagnosticsLastProgressCode | Unset
        if isinstance(_last_progress_code, Unset):
            last_progress_code = UNSET
        else:
            last_progress_code = check_backup_schedule_pending_diagnostics_last_progress_code(_last_progress_code)

        _next_retry_at = d.pop("next_retry_at", UNSET)
        next_retry_at: datetime.datetime | Unset
        if isinstance(_next_retry_at, Unset):
            next_retry_at = UNSET
        else:
            next_retry_at = datetime.datetime.fromisoformat(_next_retry_at)

        backup_schedule_pending_diagnostics = cls(
            reason_code=reason_code,
            observed_at=observed_at,
            follow_up=follow_up,
            phase_since=phase_since,
            phase_age_seconds=phase_age_seconds,
            last_progress_at=last_progress_at,
            last_progress_code=last_progress_code,
            next_retry_at=next_retry_at,
        )

        backup_schedule_pending_diagnostics.additional_properties = d
        return backup_schedule_pending_diagnostics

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
