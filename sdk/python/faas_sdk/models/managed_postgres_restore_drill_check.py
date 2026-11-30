from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.managed_postgres_restore_drill_check_code import (
    ManagedPostgresRestoreDrillCheckCode,
    check_managed_postgres_restore_drill_check_code,
)
from ..models.managed_postgres_restore_drill_check_status import (
    ManagedPostgresRestoreDrillCheckStatus,
    check_managed_postgres_restore_drill_check_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.managed_postgres_restore_drill_run import ManagedPostgresRestoreDrillRun


T = TypeVar("T", bound="ManagedPostgresRestoreDrillCheck")


@_attrs_define
class ManagedPostgresRestoreDrillCheck:
    """Freshness verdict for the latest attempt on the current source data identity."""

    source_database_id: UUID
    passed: bool
    """Whether the latest attempt passed its SQL check within the age limit."""
    status: ManagedPostgresRestoreDrillCheckStatus
    code: ManagedPostgresRestoreDrillCheckCode
    detail: str
    """Explanation of the freshness verdict."""
    evaluated_at: datetime.datetime
    """Server time used to evaluate the check age."""
    max_age_seconds: float
    """Requested upper bound on the age of a successful SQL check."""
    check_age_seconds: float | Unset = UNSET
    """Age of the successful SQL check on the latest attempt when available."""
    last_success_age_seconds: float | Unset = UNSET
    """Age of the most recent successful check for the current source data."""
    latest_attempt: ManagedPostgresRestoreDrillRun | Unset = UNSET
    """Recorded progress and outcome of one restore drill."""
    last_success: ManagedPostgresRestoreDrillRun | Unset = UNSET
    """Recorded progress and outcome of one restore drill."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        source_database_id = str(self.source_database_id)

        passed = self.passed

        status: str = self.status

        code: str = self.code

        detail = self.detail

        evaluated_at = self.evaluated_at.isoformat()

        max_age_seconds = self.max_age_seconds

        check_age_seconds = self.check_age_seconds

        last_success_age_seconds = self.last_success_age_seconds

        latest_attempt: dict[str, Any] | Unset = UNSET
        if not isinstance(self.latest_attempt, Unset):
            latest_attempt = self.latest_attempt.to_dict()

        last_success: dict[str, Any] | Unset = UNSET
        if not isinstance(self.last_success, Unset):
            last_success = self.last_success.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "source_database_id": source_database_id,
                "passed": passed,
                "status": status,
                "code": code,
                "detail": detail,
                "evaluated_at": evaluated_at,
                "max_age_seconds": max_age_seconds,
            }
        )
        if check_age_seconds is not UNSET:
            field_dict["check_age_seconds"] = check_age_seconds
        if last_success_age_seconds is not UNSET:
            field_dict["last_success_age_seconds"] = last_success_age_seconds
        if latest_attempt is not UNSET:
            field_dict["latest_attempt"] = latest_attempt
        if last_success is not UNSET:
            field_dict["last_success"] = last_success

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.managed_postgres_restore_drill_run import ManagedPostgresRestoreDrillRun

        d = dict(src_dict)
        source_database_id = UUID(d.pop("source_database_id"))

        passed = d.pop("passed")

        status = check_managed_postgres_restore_drill_check_status(d.pop("status"))

        code = check_managed_postgres_restore_drill_check_code(d.pop("code"))

        detail = d.pop("detail")

        evaluated_at = datetime.datetime.fromisoformat(d.pop("evaluated_at"))

        max_age_seconds = d.pop("max_age_seconds")

        check_age_seconds = d.pop("check_age_seconds", UNSET)

        last_success_age_seconds = d.pop("last_success_age_seconds", UNSET)

        _latest_attempt = d.pop("latest_attempt", UNSET)
        latest_attempt: ManagedPostgresRestoreDrillRun | Unset
        if isinstance(_latest_attempt, Unset):
            latest_attempt = UNSET
        else:
            latest_attempt = ManagedPostgresRestoreDrillRun.from_dict(_latest_attempt)

        _last_success = d.pop("last_success", UNSET)
        last_success: ManagedPostgresRestoreDrillRun | Unset
        if isinstance(_last_success, Unset):
            last_success = UNSET
        else:
            last_success = ManagedPostgresRestoreDrillRun.from_dict(_last_success)

        managed_postgres_restore_drill_check = cls(
            source_database_id=source_database_id,
            passed=passed,
            status=status,
            code=code,
            detail=detail,
            evaluated_at=evaluated_at,
            max_age_seconds=max_age_seconds,
            check_age_seconds=check_age_seconds,
            last_success_age_seconds=last_success_age_seconds,
            latest_attempt=latest_attempt,
            last_success=last_success,
        )

        managed_postgres_restore_drill_check.additional_properties = d
        return managed_postgres_restore_drill_check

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
