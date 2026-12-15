from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.postgres_migration_writer_case_check import (
    PostgresMigrationWriterCaseCheck,
    check_postgres_migration_writer_case_check,
)
from ..models.postgres_migration_writer_case_status import (
    PostgresMigrationWriterCaseStatus,
    check_postgres_migration_writer_case_status,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="PostgresMigrationWriterCase")


@_attrs_define
class PostgresMigrationWriterCase:
    """The result of exercising one application writer during a migration rehearsal."""

    name: str
    status: PostgresMigrationWriterCaseStatus
    code: str
    check: PostgresMigrationWriterCaseCheck | Unset = UNSET
    sqlstate: str | Unset = UNSET
    rows_affected: int | Unset = UNSET
    verify_args: list[str] | Unset = UNSET
    """Commit-pinned local CLI arguments for this writer case."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        name = self.name

        status: str = self.status

        code = self.code

        check: str | Unset = UNSET
        if not isinstance(self.check, Unset):
            check = self.check

        sqlstate = self.sqlstate

        rows_affected = self.rows_affected

        verify_args: list[str] | Unset = UNSET
        if not isinstance(self.verify_args, Unset):
            verify_args = self.verify_args

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "name": name,
                "status": status,
                "code": code,
            }
        )
        if check is not UNSET:
            field_dict["check"] = check
        if sqlstate is not UNSET:
            field_dict["sqlstate"] = sqlstate
        if rows_affected is not UNSET:
            field_dict["rows_affected"] = rows_affected
        if verify_args is not UNSET:
            field_dict["verify_args"] = verify_args

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        name = d.pop("name")

        status = check_postgres_migration_writer_case_status(d.pop("status"))

        code = d.pop("code")

        _check = d.pop("check", UNSET)
        check: PostgresMigrationWriterCaseCheck | Unset
        if isinstance(_check, Unset):
            check = UNSET
        else:
            check = check_postgres_migration_writer_case_check(_check)

        sqlstate = d.pop("sqlstate", UNSET)

        rows_affected = d.pop("rows_affected", UNSET)

        verify_args = cast(list[str], d.pop("verify_args", UNSET))

        postgres_migration_writer_case = cls(
            name=name,
            status=status,
            code=code,
            check=check,
            sqlstate=sqlstate,
            rows_affected=rows_affected,
            verify_args=verify_args,
        )

        postgres_migration_writer_case.additional_properties = d
        return postgres_migration_writer_case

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
