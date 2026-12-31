from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.migration_risk_effect import MigrationRiskEffect, check_migration_risk_effect
from ..types import UNSET, Unset

T = TypeVar("T", bound="MigrationRisk")


@_attrs_define
class MigrationRisk:
    """One statement of a new SQL migration that can break or slow the serving release."""

    code: str
    """What the statement does, such as column_dropped or index_build_blocks_writes."""
    effect: MigrationRiskEffect
    path: str
    """The migration file, relative to the source."""
    next_action: str
    """The safe way to make the change."""
    line: int | Unset = UNSET
    schema: str | Unset = UNSET
    table: str | Unset = UNSET
    column: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        code = self.code

        effect: str = self.effect

        path = self.path

        next_action = self.next_action

        line = self.line

        schema = self.schema

        table = self.table

        column = self.column

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "code": code,
                "effect": effect,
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
        if column is not UNSET:
            field_dict["column"] = column

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        code = d.pop("code")

        effect = check_migration_risk_effect(d.pop("effect"))

        path = d.pop("path")

        next_action = d.pop("next_action")

        line = d.pop("line", UNSET)

        schema = d.pop("schema", UNSET)

        table = d.pop("table", UNSET)

        column = d.pop("column", UNSET)

        migration_risk = cls(
            code=code,
            effect=effect,
            path=path,
            next_action=next_action,
            line=line,
            schema=schema,
            table=table,
            column=column,
        )

        migration_risk.additional_properties = d
        return migration_risk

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
