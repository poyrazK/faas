from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.postgres_migration_lock_risk_code import (
    PostgresMigrationLockRiskCode,
    check_postgres_migration_lock_risk_code,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="PostgresMigrationLockRisk")


@_attrs_define
class PostgresMigrationLockRisk:
    """Advisory finding from a candidate SQL migration."""

    code: PostgresMigrationLockRiskCode
    path: str
    """Repository-relative path to the migration file."""
    next_action: str
    line: int | Unset = UNSET
    schema: str | Unset = UNSET
    table: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        code: str = self.code

        path = self.path

        next_action = self.next_action

        line = self.line

        schema = self.schema

        table = self.table

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "code": code,
                "path": path,
                "next_action": next_action,
            }
        )
        if line is not UNSET:
            field_dict["line"] = line
        if schema is not UNSET:
            field_dict["schema"] = schema
        if table is not UNSET:
            field_dict["table"] = table

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        code = check_postgres_migration_lock_risk_code(d.pop("code"))

        path = d.pop("path")

        next_action = d.pop("next_action")

        line = d.pop("line", UNSET)

        schema = d.pop("schema", UNSET)

        table = d.pop("table", UNSET)

        postgres_migration_lock_risk = cls(
            code=code,
            path=path,
            next_action=next_action,
            line=line,
            schema=schema,
            table=table,
        )

        postgres_migration_lock_risk.additional_properties = d
        return postgres_migration_lock_risk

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
