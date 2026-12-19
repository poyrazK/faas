from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.managed_postgres_restore_drill_run_status import (
    ManagedPostgresRestoreDrillRunStatus,
    check_managed_postgres_restore_drill_run_status,
)
from ..models.managed_postgres_restore_drill_run_step import (
    ManagedPostgresRestoreDrillRunStep,
    check_managed_postgres_restore_drill_run_step,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.managed_postgres_restore_drill_row_check_result import ManagedPostgresRestoreDrillRowCheckResult


T = TypeVar("T", bound="ManagedPostgresRestoreDrillRun")


@_attrs_define
class ManagedPostgresRestoreDrillRun:
    """Recorded progress and outcome of one restore drill."""

    run_id: UUID
    source_database_id: UUID
    point_in_time: datetime.datetime
    status: ManagedPostgresRestoreDrillRunStatus
    step: ManagedPostgresRestoreDrillRunStep
    created_at: datetime.datetime
    expires_at: datetime.datetime
    """Deadline for restoring and checking the copy. Cleanup can continue afterward."""
    expect_table: str | Unset = UNSET
    """The table the read-only check was asked to read."""
    code: str | Unset = UNSET
    """Stable outcome code once the check has passed or the run has failed."""
    checked_at: datetime.datetime | Unset = UNSET
    """When the SQL check succeeded."""
    cleaned_at: datetime.datetime | Unset = UNSET
    """When cleanup was confirmed."""
    time_to_check_ms: int | Unset = UNSET
    """Elapsed time from admission to a successful SQL check."""
    matches_current_source: bool | Unset = UNSET
    """On history lists, true when the run used the current source data identity."""
    check_results: list[ManagedPostgresRestoreDrillRowCheckResult] | Unset = UNSET
    """Named verdicts in request order."""
    schedule_revision: UUID | Unset = UNSET
    """Schedule revision that admitted this run."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        run_id = str(self.run_id)

        source_database_id = str(self.source_database_id)

        point_in_time = self.point_in_time.isoformat()

        status: str = self.status

        step: str = self.step

        created_at = self.created_at.isoformat()

        expires_at = self.expires_at.isoformat()

        expect_table = self.expect_table

        code = self.code

        checked_at: str | Unset = UNSET
        if not isinstance(self.checked_at, Unset):
            checked_at = self.checked_at.isoformat()

        cleaned_at: str | Unset = UNSET
        if not isinstance(self.cleaned_at, Unset):
            cleaned_at = self.cleaned_at.isoformat()

        time_to_check_ms = self.time_to_check_ms

        matches_current_source = self.matches_current_source

        check_results: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.check_results, Unset):
            check_results = []
            for check_results_item_data in self.check_results:
                check_results_item = check_results_item_data.to_dict()
                check_results.append(check_results_item)

        schedule_revision: str | Unset = UNSET
        if not isinstance(self.schedule_revision, Unset):
            schedule_revision = str(self.schedule_revision)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "run_id": run_id,
                "source_database_id": source_database_id,
                "point_in_time": point_in_time,
                "status": status,
                "step": step,
                "created_at": created_at,
                "expires_at": expires_at,
            }
        )
        if expect_table is not UNSET:
            field_dict["expect_table"] = expect_table
        if code is not UNSET:
            field_dict["code"] = code
        if checked_at is not UNSET:
            field_dict["checked_at"] = checked_at
        if cleaned_at is not UNSET:
            field_dict["cleaned_at"] = cleaned_at
        if time_to_check_ms is not UNSET:
            field_dict["time_to_check_ms"] = time_to_check_ms
        if matches_current_source is not UNSET:
            field_dict["matches_current_source"] = matches_current_source
        if check_results is not UNSET:
            field_dict["check_results"] = check_results
        if schedule_revision is not UNSET:
            field_dict["schedule_revision"] = schedule_revision

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.managed_postgres_restore_drill_row_check_result import ManagedPostgresRestoreDrillRowCheckResult

        d = dict(src_dict)
        run_id = UUID(d.pop("run_id"))

        source_database_id = UUID(d.pop("source_database_id"))

        point_in_time = datetime.datetime.fromisoformat(d.pop("point_in_time"))

        status = check_managed_postgres_restore_drill_run_status(d.pop("status"))

        step = check_managed_postgres_restore_drill_run_step(d.pop("step"))

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        expires_at = datetime.datetime.fromisoformat(d.pop("expires_at"))

        expect_table = d.pop("expect_table", UNSET)

        code = d.pop("code", UNSET)

        _checked_at = d.pop("checked_at", UNSET)
        checked_at: datetime.datetime | Unset
        if isinstance(_checked_at, Unset):
            checked_at = UNSET
        else:
            checked_at = datetime.datetime.fromisoformat(_checked_at)

        _cleaned_at = d.pop("cleaned_at", UNSET)
        cleaned_at: datetime.datetime | Unset
        if isinstance(_cleaned_at, Unset):
            cleaned_at = UNSET
        else:
            cleaned_at = datetime.datetime.fromisoformat(_cleaned_at)

        time_to_check_ms = d.pop("time_to_check_ms", UNSET)

        matches_current_source = d.pop("matches_current_source", UNSET)

        _check_results = d.pop("check_results", UNSET)
        check_results: list[ManagedPostgresRestoreDrillRowCheckResult] | Unset = UNSET
        if _check_results is not UNSET:
            check_results = []
            for check_results_item_data in _check_results:
                check_results_item = ManagedPostgresRestoreDrillRowCheckResult.from_dict(check_results_item_data)

                check_results.append(check_results_item)

        _schedule_revision = d.pop("schedule_revision", UNSET)
        schedule_revision: UUID | Unset
        if isinstance(_schedule_revision, Unset):
            schedule_revision = UNSET
        else:
            schedule_revision = UUID(_schedule_revision)

        managed_postgres_restore_drill_run = cls(
            run_id=run_id,
            source_database_id=source_database_id,
            point_in_time=point_in_time,
            status=status,
            step=step,
            created_at=created_at,
            expires_at=expires_at,
            expect_table=expect_table,
            code=code,
            checked_at=checked_at,
            cleaned_at=cleaned_at,
            time_to_check_ms=time_to_check_ms,
            matches_current_source=matches_current_source,
            check_results=check_results,
            schedule_revision=schedule_revision,
        )

        managed_postgres_restore_drill_run.additional_properties = d
        return managed_postgres_restore_drill_run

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
