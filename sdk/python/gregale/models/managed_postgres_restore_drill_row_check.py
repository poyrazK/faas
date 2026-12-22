from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define

from ..models.managed_postgres_restore_drill_row_check_kind import (
    ManagedPostgresRestoreDrillRowCheckKind,
    check_managed_postgres_restore_drill_row_check_kind,
)

T = TypeVar("T", bound="ManagedPostgresRestoreDrillRowCheck")


@_attrs_define
class ManagedPostgresRestoreDrillRowCheck:
    """Named test of one exact column value in a local table on the drill copy."""

    name: str
    """Unique name within the drill."""
    kind: ManagedPostgresRestoreDrillRowCheckKind
    table: str
    key_column: str
    key_value: str
    """PostgreSQL text representation of the key with a limit of 256 UTF-8 bytes."""

    def to_dict(self) -> dict[str, Any]:
        name = self.name

        kind: str = self.kind

        table = self.table

        key_column = self.key_column

        key_value = self.key_value

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "name": name,
                "kind": kind,
                "table": table,
                "key_column": key_column,
                "key_value": key_value,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        name = d.pop("name")

        kind = check_managed_postgres_restore_drill_row_check_kind(d.pop("kind"))

        table = d.pop("table")

        key_column = d.pop("key_column")

        key_value = d.pop("key_value")

        managed_postgres_restore_drill_row_check = cls(
            name=name,
            kind=kind,
            table=table,
            key_column=key_column,
            key_value=key_value,
        )

        return managed_postgres_restore_drill_row_check
