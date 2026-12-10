from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.postgres_migration_lock_probe_outcome import (
    PostgresMigrationLockProbeOutcome,
    check_postgres_migration_lock_probe_outcome,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="PostgresMigrationLockProbe")


@_attrs_define
class PostgresMigrationLockProbe:
    """Outcome of a PostgreSQL index migration under a synthetic writer transaction."""

    outcome: PostgresMigrationLockProbeOutcome
    code: str | Unset = UNSET
    """Machine-readable reason when the probe was skipped."""
    path: str | Unset = UNSET
    """Repository-relative migration filename."""
    line: int | Unset = UNSET
    schema: str | Unset = UNSET
    table: str | Unset = UNSET
    lock_budget_ms: int | Unset = UNSET
    """Configured PostgreSQL lock timeout in milliseconds."""
    next_action: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        outcome: str = self.outcome

        code = self.code

        path = self.path

        line = self.line

        schema = self.schema

        table = self.table

        lock_budget_ms = self.lock_budget_ms

        next_action = self.next_action

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "outcome": outcome,
            }
        )
        if code is not UNSET:
            field_dict["code"] = code
        if path is not UNSET:
            field_dict["path"] = path
        if line is not UNSET:
            field_dict["line"] = line
        if schema is not UNSET:
            field_dict["schema"] = schema
        if table is not UNSET:
            field_dict["table"] = table
        if lock_budget_ms is not UNSET:
            field_dict["lock_budget_ms"] = lock_budget_ms
        if next_action is not UNSET:
            field_dict["next_action"] = next_action

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        outcome = check_postgres_migration_lock_probe_outcome(d.pop("outcome"))

        code = d.pop("code", UNSET)

        path = d.pop("path", UNSET)

        line = d.pop("line", UNSET)

        schema = d.pop("schema", UNSET)

        table = d.pop("table", UNSET)

        lock_budget_ms = d.pop("lock_budget_ms", UNSET)

        next_action = d.pop("next_action", UNSET)

        postgres_migration_lock_probe = cls(
            outcome=outcome,
            code=code,
            path=path,
            line=line,
            schema=schema,
            table=table,
            lock_budget_ms=lock_budget_ms,
            next_action=next_action,
        )

        postgres_migration_lock_probe.additional_properties = d
        return postgres_migration_lock_probe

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
