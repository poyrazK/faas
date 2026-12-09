from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.postgres_migration_writer_compatibility_status import (
    PostgresMigrationWriterCompatibilityStatus,
    check_postgres_migration_writer_compatibility_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.postgres_migration_writer_case import PostgresMigrationWriterCase


T = TypeVar("T", bound="PostgresMigrationWriterCompatibility")


@_attrs_define
class PostgresMigrationWriterCompatibility:
    """Evidence that the reviewed migration is compatible with the configured writer cases."""

    status: PostgresMigrationWriterCompatibilityStatus
    code: str
    path: str
    """Repository-relative migration file."""
    fixture_path: str
    """Repository-relative writer fixture."""
    run_id: UUID | Unset = UNSET
    """Separate managed writer rehearsal."""
    postgres_major: int | Unset = UNSET
    """PostgreSQL major tested by the writer attempt."""
    cases: list[PostgresMigrationWriterCase] | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        code = self.code

        path = self.path

        fixture_path = self.fixture_path

        run_id: str | Unset = UNSET
        if not isinstance(self.run_id, Unset):
            run_id = str(self.run_id)

        postgres_major = self.postgres_major

        cases: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.cases, Unset):
            cases = []
            for cases_item_data in self.cases:
                cases_item = cases_item_data.to_dict()
                cases.append(cases_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "code": code,
                "path": path,
                "fixture_path": fixture_path,
            }
        )
        if run_id is not UNSET:
            field_dict["run_id"] = run_id
        if postgres_major is not UNSET:
            field_dict["postgres_major"] = postgres_major
        if cases is not UNSET:
            field_dict["cases"] = cases

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.postgres_migration_writer_case import PostgresMigrationWriterCase

        d = dict(src_dict)
        status = check_postgres_migration_writer_compatibility_status(d.pop("status"))

        code = d.pop("code")

        path = d.pop("path")

        fixture_path = d.pop("fixture_path")

        _run_id = d.pop("run_id", UNSET)
        run_id: UUID | Unset
        if isinstance(_run_id, Unset):
            run_id = UNSET
        else:
            run_id = UUID(_run_id)

        postgres_major = d.pop("postgres_major", UNSET)

        _cases = d.pop("cases", UNSET)
        cases: list[PostgresMigrationWriterCase] | Unset = UNSET
        if _cases is not UNSET:
            cases = []
            for cases_item_data in _cases:
                cases_item = PostgresMigrationWriterCase.from_dict(cases_item_data)

                cases.append(cases_item)

        postgres_migration_writer_compatibility = cls(
            status=status,
            code=code,
            path=path,
            fixture_path=fixture_path,
            run_id=run_id,
            postgres_major=postgres_major,
            cases=cases,
        )

        postgres_migration_writer_compatibility.additional_properties = d
        return postgres_migration_writer_compatibility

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
