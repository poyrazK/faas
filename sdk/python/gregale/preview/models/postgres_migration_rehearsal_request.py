from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="PostgresMigrationRehearsalRequest")


@_attrs_define
class PostgresMigrationRehearsalRequest:
    """SQL-only rehearsal plan. The request body accepts at most 1 MiB, with up to 32 migrations and 256 KiB of SQL across
    all fields.

    """

    attempt_id: UUID
    """Caller-generated canonical UUID reused when retrying the same plan."""
    source_database_id: UUID
    """Managed database whose app migration binding authorizes the rehearsal."""
    base_sha: str
    head_sha: str
    base_migrations: list[str]
    fixture_sql: str
    """Synthetic fixtures applied after the base migrations."""
    base_smoke_sql: str
    """Base runtime query that must return one true boolean."""
    head_smoke_sql: str
    """Candidate runtime query that must return one true boolean."""
    head_migrations: list[str] | None | Unset = UNSET
    """Added candidate migrations."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        attempt_id = str(self.attempt_id)

        source_database_id = str(self.source_database_id)

        base_sha = self.base_sha

        head_sha = self.head_sha

        base_migrations = self.base_migrations

        fixture_sql = self.fixture_sql

        base_smoke_sql = self.base_smoke_sql

        head_smoke_sql = self.head_smoke_sql

        head_migrations: list[str] | None | Unset
        if isinstance(self.head_migrations, Unset):
            head_migrations = UNSET
        elif isinstance(self.head_migrations, list):
            head_migrations = self.head_migrations

        else:
            head_migrations = self.head_migrations

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "attempt_id": attempt_id,
                "source_database_id": source_database_id,
                "base_sha": base_sha,
                "head_sha": head_sha,
                "base_migrations": base_migrations,
                "fixture_sql": fixture_sql,
                "base_smoke_sql": base_smoke_sql,
                "head_smoke_sql": head_smoke_sql,
            }
        )
        if head_migrations is not UNSET:
            field_dict["head_migrations"] = head_migrations

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        attempt_id = UUID(d.pop("attempt_id"))

        source_database_id = UUID(d.pop("source_database_id"))

        base_sha = d.pop("base_sha")

        head_sha = d.pop("head_sha")

        base_migrations = cast(list[str], d.pop("base_migrations"))

        fixture_sql = d.pop("fixture_sql")

        base_smoke_sql = d.pop("base_smoke_sql")

        head_smoke_sql = d.pop("head_smoke_sql")

        def _parse_head_migrations(data: object) -> list[str] | None | Unset:
            if data is None:
                return data
            if isinstance(data, Unset):
                return data
            try:
                if not isinstance(data, list):
                    raise TypeError()
                head_migrations_type_0 = cast(list[str], data)

                return head_migrations_type_0
            except (TypeError, ValueError, AttributeError, KeyError):
                pass
            return cast(list[str] | None | Unset, data)

        head_migrations = _parse_head_migrations(d.pop("head_migrations", UNSET))

        postgres_migration_rehearsal_request = cls(
            attempt_id=attempt_id,
            source_database_id=source_database_id,
            base_sha=base_sha,
            head_sha=head_sha,
            base_migrations=base_migrations,
            fixture_sql=fixture_sql,
            base_smoke_sql=base_smoke_sql,
            head_smoke_sql=head_smoke_sql,
            head_migrations=head_migrations,
        )

        postgres_migration_rehearsal_request.additional_properties = d
        return postgres_migration_rehearsal_request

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
