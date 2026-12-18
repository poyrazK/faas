from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.postgres_migration_traffic_budget_operation import (
    PostgresMigrationTrafficBudgetOperation,
    check_postgres_migration_traffic_budget_operation,
)
from ..models.postgres_migration_traffic_budget_status import (
    PostgresMigrationTrafficBudgetStatus,
    check_postgres_migration_traffic_budget_status,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="PostgresMigrationTrafficBudget")


@_attrs_define
class PostgresMigrationTrafficBudget:
    """Decision for the sampled read and write against the required candidate migration files."""

    status: PostgresMigrationTrafficBudgetStatus
    code: str
    """Machine-readable reason for the decision."""
    next_action: str
    path: str | Unset = UNSET
    """Repository-relative migration filename for a violation."""
    workload: str | Unset = UNSET
    """Named workload responsible for the aggregate decision."""
    operation: PostgresMigrationTrafficBudgetOperation | Unset = UNSET
    limit_ms: int | Unset = UNSET
    """Workload lock timeout or configured extra latency limit in milliseconds."""
    observed_ms: int | Unset = UNSET
    """Observed extra elapsed time over baseline for a latency violation."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        code = self.code

        next_action = self.next_action

        path = self.path

        workload = self.workload

        operation: str | Unset = UNSET
        if not isinstance(self.operation, Unset):
            operation = self.operation

        limit_ms = self.limit_ms

        observed_ms = self.observed_ms

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "code": code,
                "next_action": next_action,
            }
        )
        if path is not UNSET:
            field_dict["path"] = path
        if workload is not UNSET:
            field_dict["workload"] = workload
        if operation is not UNSET:
            field_dict["operation"] = operation
        if limit_ms is not UNSET:
            field_dict["limit_ms"] = limit_ms
        if observed_ms is not UNSET:
            field_dict["observed_ms"] = observed_ms

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        status = check_postgres_migration_traffic_budget_status(d.pop("status"))

        code = d.pop("code")

        next_action = d.pop("next_action")

        path = d.pop("path", UNSET)

        workload = d.pop("workload", UNSET)

        _operation = d.pop("operation", UNSET)
        operation: PostgresMigrationTrafficBudgetOperation | Unset
        if isinstance(_operation, Unset):
            operation = UNSET
        else:
            operation = check_postgres_migration_traffic_budget_operation(_operation)

        limit_ms = d.pop("limit_ms", UNSET)

        observed_ms = d.pop("observed_ms", UNSET)

        postgres_migration_traffic_budget = cls(
            status=status,
            code=code,
            next_action=next_action,
            path=path,
            workload=workload,
            operation=operation,
            limit_ms=limit_ms,
            observed_ms=observed_ms,
        )

        postgres_migration_traffic_budget.additional_properties = d
        return postgres_migration_traffic_budget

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
