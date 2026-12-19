from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define

from ..types import UNSET, Unset

T = TypeVar("T", bound="RunManagedPostgresRestoreDrillScheduleRequest")


@_attrs_define
class RunManagedPostgresRestoreDrillScheduleRequest:
    """Request for one immediate run of the active restore drill schedule."""

    request_id: UUID
    """Stable request ID for retrying the same start."""
    schedule_revision: UUID | Unset = UNSET
    """Active schedule revision required for a new run."""

    def to_dict(self) -> dict[str, Any]:
        request_id = str(self.request_id)

        schedule_revision: str | Unset = UNSET
        if not isinstance(self.schedule_revision, Unset):
            schedule_revision = str(self.schedule_revision)

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "request_id": request_id,
            }
        )
        if schedule_revision is not UNSET:
            field_dict["schedule_revision"] = schedule_revision

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        request_id = UUID(d.pop("request_id"))

        _schedule_revision = d.pop("schedule_revision", UNSET)
        schedule_revision: UUID | Unset
        if isinstance(_schedule_revision, Unset):
            schedule_revision = UNSET
        else:
            schedule_revision = UUID(_schedule_revision)

        run_managed_postgres_restore_drill_schedule_request = cls(
            request_id=request_id,
            schedule_revision=schedule_revision,
        )

        return run_managed_postgres_restore_drill_schedule_request
