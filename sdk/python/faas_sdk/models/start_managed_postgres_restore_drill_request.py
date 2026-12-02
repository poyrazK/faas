from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define

from ..types import UNSET, Unset

T = TypeVar("T", bound="StartManagedPostgresRestoreDrillRequest")


@_attrs_define
class StartManagedPostgresRestoreDrillRequest:
    """Point-in-time restore and bounded SQL check of a temporary copy."""

    run_id: UUID
    """Caller-supplied ID to reuse when retrying."""
    point_in_time: datetime.datetime
    """Point inside the source database's restore window."""
    expect_table: str | Unset = UNSET
    """Optional unquoted schema.table name to check on the copy."""

    def to_dict(self) -> dict[str, Any]:
        run_id = str(self.run_id)

        point_in_time = self.point_in_time.isoformat()

        expect_table = self.expect_table

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "run_id": run_id,
                "point_in_time": point_in_time,
            }
        )
        if expect_table is not UNSET:
            field_dict["expect_table"] = expect_table

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        run_id = UUID(d.pop("run_id"))

        point_in_time = datetime.datetime.fromisoformat(d.pop("point_in_time"))

        expect_table = d.pop("expect_table", UNSET)

        start_managed_postgres_restore_drill_request = cls(
            run_id=run_id,
            point_in_time=point_in_time,
            expect_table=expect_table,
        )

        return start_managed_postgres_restore_drill_request
