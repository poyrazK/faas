from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.database_restore_switch_target import DatabaseRestoreSwitchTarget


T = TypeVar("T", bound="CreateDatabaseSwitchRequest")


@_attrs_define
class CreateDatabaseSwitchRequest:
    """Restore a managed database the app binds and move the app to the copy, keeping its code."""

    database_id: UUID
    """The managed database the app's bindings point at."""
    name: str
    """Name of the restored copy; it becomes the app's database."""
    point_in_time: datetime.datetime
    """A time inside the database's restore range. Writes after it stay only in the source database."""
    scope: str | Unset = UNSET
    """The environment whose bindings move; empty is the default scope."""
    expected_plan_hash: str | Unset = UNSET
    """Optional expiring hash returned by a restore switch preview. A stale review returns a conflict."""
    rehearsal_run_id: UUID | Unset = UNSET
    """App recovery rehearsal from the reviewed preview. Requires expected_plan_hash."""
    expected_rehearsal_target: DatabaseRestoreSwitchTarget | Unset = UNSET
    """Identities from the saved rehearsal-backed review. Requires expected_plan_hash and rehearsal_run_id on the
    switch request."""

    def to_dict(self) -> dict[str, Any]:
        database_id = str(self.database_id)

        name = self.name

        point_in_time = self.point_in_time.isoformat()

        scope = self.scope

        expected_plan_hash = self.expected_plan_hash

        rehearsal_run_id: str | Unset = UNSET
        if not isinstance(self.rehearsal_run_id, Unset):
            rehearsal_run_id = str(self.rehearsal_run_id)

        expected_rehearsal_target: dict[str, Any] | Unset = UNSET
        if not isinstance(self.expected_rehearsal_target, Unset):
            expected_rehearsal_target = self.expected_rehearsal_target.to_dict()

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "database_id": database_id,
                "name": name,
                "point_in_time": point_in_time,
            }
        )
        if scope is not UNSET:
            field_dict["scope"] = scope
        if expected_plan_hash is not UNSET:
            field_dict["expected_plan_hash"] = expected_plan_hash
        if rehearsal_run_id is not UNSET:
            field_dict["rehearsal_run_id"] = rehearsal_run_id
        if expected_rehearsal_target is not UNSET:
            field_dict["expected_rehearsal_target"] = expected_rehearsal_target

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.database_restore_switch_target import DatabaseRestoreSwitchTarget

        d = dict(src_dict)
        database_id = UUID(d.pop("database_id"))

        name = d.pop("name")

        point_in_time = datetime.datetime.fromisoformat(d.pop("point_in_time"))

        scope = d.pop("scope", UNSET)

        expected_plan_hash = d.pop("expected_plan_hash", UNSET)

        _rehearsal_run_id = d.pop("rehearsal_run_id", UNSET)
        rehearsal_run_id: UUID | Unset
        if isinstance(_rehearsal_run_id, Unset):
            rehearsal_run_id = UNSET
        else:
            rehearsal_run_id = UUID(_rehearsal_run_id)

        _expected_rehearsal_target = d.pop("expected_rehearsal_target", UNSET)
        expected_rehearsal_target: DatabaseRestoreSwitchTarget | Unset
        if isinstance(_expected_rehearsal_target, Unset):
            expected_rehearsal_target = UNSET
        else:
            expected_rehearsal_target = DatabaseRestoreSwitchTarget.from_dict(_expected_rehearsal_target)

        create_database_switch_request = cls(
            database_id=database_id,
            name=name,
            point_in_time=point_in_time,
            scope=scope,
            expected_plan_hash=expected_plan_hash,
            rehearsal_run_id=rehearsal_run_id,
            expected_rehearsal_target=expected_rehearsal_target,
        )

        return create_database_switch_request
