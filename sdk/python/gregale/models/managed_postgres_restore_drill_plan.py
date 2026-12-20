from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.managed_postgres_restore_drill_plan_billing import (
    ManagedPostgresRestoreDrillPlanBilling,
    check_managed_postgres_restore_drill_plan_billing,
)
from ..models.managed_postgres_restore_drill_plan_status import (
    ManagedPostgresRestoreDrillPlanStatus,
    check_managed_postgres_restore_drill_plan_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.managed_postgres_restore_drill_branch_capacity import ManagedPostgresRestoreDrillBranchCapacity
    from ..models.managed_postgres_restore_readiness import ManagedPostgresRestoreReadiness


T = TypeVar("T", bound="ManagedPostgresRestoreDrillPlan")


@_attrs_define
class ManagedPostgresRestoreDrillPlan:
    """Read-only assessment of a possible managed PostgreSQL restore drill."""

    source_database_id: UUID
    status: ManagedPostgresRestoreDrillPlanStatus
    code: str
    """Stable reason for the plan status."""
    detail: str
    """Explanation of the plan result."""
    evaluated_at: datetime.datetime
    copy_ttl_seconds: int
    """Expiry interval of the drill copy."""
    billing: ManagedPostgresRestoreDrillPlanBilling
    next_action: str
    """Stable action code such as start_restore_drill or free_branch_slot."""
    restore_readiness: ManagedPostgresRestoreReadiness | Unset = UNSET
    """Evidence about restore bounds from the single-database metadata read. Provider retention settings establish
    a time limit. Recovering data at a given point is verified by restoring a copy."""
    point_in_time: datetime.datetime | Unset = UNSET
    """Proposed point inside the reported bounds or the retention policy. An unknown verdict means the point still
    requires verification."""
    expect_table: str | Unset = UNSET
    """Table check to request when the drill starts."""
    branch_capacity: ManagedPostgresRestoreDrillBranchCapacity | Unset = UNSET
    """Observed usage of the owner's short-lived branch allowance."""
    command_args: list[str] | Unset = UNSET
    """CLI argument vector including the executable and a reusable run ID. Present for a ready plan."""
    verification_command_args: list[str] | Unset = UNSET
    """Optional CLI argument vector for explicitly testing an unconfirmed restore point within the retention
    policy. Starting the drill uses a short-lived branch slot and standard branch billing."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        source_database_id = str(self.source_database_id)

        status: str = self.status

        code = self.code

        detail = self.detail

        evaluated_at = self.evaluated_at.isoformat()

        copy_ttl_seconds = self.copy_ttl_seconds

        billing: str = self.billing

        next_action = self.next_action

        restore_readiness: dict[str, Any] | Unset = UNSET
        if not isinstance(self.restore_readiness, Unset):
            restore_readiness = self.restore_readiness.to_dict()

        point_in_time: str | Unset = UNSET
        if not isinstance(self.point_in_time, Unset):
            point_in_time = self.point_in_time.isoformat()

        expect_table = self.expect_table

        branch_capacity: dict[str, Any] | Unset = UNSET
        if not isinstance(self.branch_capacity, Unset):
            branch_capacity = self.branch_capacity.to_dict()

        command_args: list[str] | Unset = UNSET
        if not isinstance(self.command_args, Unset):
            command_args = self.command_args

        verification_command_args: list[str] | Unset = UNSET
        if not isinstance(self.verification_command_args, Unset):
            verification_command_args = self.verification_command_args

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "source_database_id": source_database_id,
                "status": status,
                "code": code,
                "detail": detail,
                "evaluated_at": evaluated_at,
                "copy_ttl_seconds": copy_ttl_seconds,
                "billing": billing,
                "next_action": next_action,
            }
        )
        if restore_readiness is not UNSET:
            field_dict["restore_readiness"] = restore_readiness
        if point_in_time is not UNSET:
            field_dict["point_in_time"] = point_in_time
        if expect_table is not UNSET:
            field_dict["expect_table"] = expect_table
        if branch_capacity is not UNSET:
            field_dict["branch_capacity"] = branch_capacity
        if command_args is not UNSET:
            field_dict["command_args"] = command_args
        if verification_command_args is not UNSET:
            field_dict["verification_command_args"] = verification_command_args

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.managed_postgres_restore_drill_branch_capacity import ManagedPostgresRestoreDrillBranchCapacity
        from ..models.managed_postgres_restore_readiness import ManagedPostgresRestoreReadiness

        d = dict(src_dict)
        source_database_id = UUID(d.pop("source_database_id"))

        status = check_managed_postgres_restore_drill_plan_status(d.pop("status"))

        code = d.pop("code")

        detail = d.pop("detail")

        evaluated_at = datetime.datetime.fromisoformat(d.pop("evaluated_at"))

        copy_ttl_seconds = d.pop("copy_ttl_seconds")

        billing = check_managed_postgres_restore_drill_plan_billing(d.pop("billing"))

        next_action = d.pop("next_action")

        _restore_readiness = d.pop("restore_readiness", UNSET)
        restore_readiness: ManagedPostgresRestoreReadiness | Unset
        if isinstance(_restore_readiness, Unset):
            restore_readiness = UNSET
        else:
            restore_readiness = ManagedPostgresRestoreReadiness.from_dict(_restore_readiness)

        _point_in_time = d.pop("point_in_time", UNSET)
        point_in_time: datetime.datetime | Unset
        if isinstance(_point_in_time, Unset):
            point_in_time = UNSET
        else:
            point_in_time = datetime.datetime.fromisoformat(_point_in_time)

        expect_table = d.pop("expect_table", UNSET)

        _branch_capacity = d.pop("branch_capacity", UNSET)
        branch_capacity: ManagedPostgresRestoreDrillBranchCapacity | Unset
        if isinstance(_branch_capacity, Unset):
            branch_capacity = UNSET
        else:
            branch_capacity = ManagedPostgresRestoreDrillBranchCapacity.from_dict(_branch_capacity)

        command_args = cast(list[str], d.pop("command_args", UNSET))

        verification_command_args = cast(list[str], d.pop("verification_command_args", UNSET))

        managed_postgres_restore_drill_plan = cls(
            source_database_id=source_database_id,
            status=status,
            code=code,
            detail=detail,
            evaluated_at=evaluated_at,
            copy_ttl_seconds=copy_ttl_seconds,
            billing=billing,
            next_action=next_action,
            restore_readiness=restore_readiness,
            point_in_time=point_in_time,
            expect_table=expect_table,
            branch_capacity=branch_capacity,
            command_args=command_args,
            verification_command_args=verification_command_args,
        )

        managed_postgres_restore_drill_plan.additional_properties = d
        return managed_postgres_restore_drill_plan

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
