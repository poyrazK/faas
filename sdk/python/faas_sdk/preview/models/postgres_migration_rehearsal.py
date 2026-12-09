from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.postgres_migration_rehearsal_status import (
    PostgresMigrationRehearsalStatus,
    check_postgres_migration_rehearsal_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.postgres_migration_smoke import PostgresMigrationSmoke


T = TypeVar("T", bound="PostgresMigrationRehearsal")


@_attrs_define
class PostgresMigrationRehearsal:
    """Sanitized managed rehearsal evidence with exact commit identities and temporary database cleanup state."""

    run_id: UUID
    app_id: UUID
    source_database_id: UUID
    database_id: UUID
    """Reserved ID for the temporary database."""
    base_sha: str
    head_sha: str
    status: PostgresMigrationRehearsalStatus
    step: str
    """Current or final rehearsal step."""
    created_at: datetime.datetime
    expires_at: datetime.datetime
    """Deadline for execution of the temporary rehearsal."""
    tested_postgres_major: int | Unset = UNSET
    """PostgreSQL major of the database that executed the rehearsal."""
    code: str | Unset = UNSET
    sqlstate: str | Unset = UNSET
    base_smoke: PostgresMigrationSmoke | Unset = UNSET
    """Outcome of one release's smoke query without the SQL or query results."""
    head_smoke: PostgresMigrationSmoke | Unset = UNSET
    """Outcome of one release's smoke query without the SQL or query results."""
    cleaned_at: datetime.datetime | Unset = UNSET
    """When cleanup completed."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        run_id = str(self.run_id)

        app_id = str(self.app_id)

        source_database_id = str(self.source_database_id)

        database_id = str(self.database_id)

        base_sha = self.base_sha

        head_sha = self.head_sha

        status: str = self.status

        step = self.step

        created_at = self.created_at.isoformat()

        expires_at = self.expires_at.isoformat()

        tested_postgres_major = self.tested_postgres_major

        code = self.code

        sqlstate = self.sqlstate

        base_smoke: dict[str, Any] | Unset = UNSET
        if not isinstance(self.base_smoke, Unset):
            base_smoke = self.base_smoke.to_dict()

        head_smoke: dict[str, Any] | Unset = UNSET
        if not isinstance(self.head_smoke, Unset):
            head_smoke = self.head_smoke.to_dict()

        cleaned_at: str | Unset = UNSET
        if not isinstance(self.cleaned_at, Unset):
            cleaned_at = self.cleaned_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "run_id": run_id,
                "app_id": app_id,
                "source_database_id": source_database_id,
                "database_id": database_id,
                "base_sha": base_sha,
                "head_sha": head_sha,
                "status": status,
                "step": step,
                "created_at": created_at,
                "expires_at": expires_at,
            }
        )
        if tested_postgres_major is not UNSET:
            field_dict["tested_postgres_major"] = tested_postgres_major
        if code is not UNSET:
            field_dict["code"] = code
        if sqlstate is not UNSET:
            field_dict["sqlstate"] = sqlstate
        if base_smoke is not UNSET:
            field_dict["base_smoke"] = base_smoke
        if head_smoke is not UNSET:
            field_dict["head_smoke"] = head_smoke
        if cleaned_at is not UNSET:
            field_dict["cleaned_at"] = cleaned_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.postgres_migration_smoke import PostgresMigrationSmoke

        d = dict(src_dict)
        run_id = UUID(d.pop("run_id"))

        app_id = UUID(d.pop("app_id"))

        source_database_id = UUID(d.pop("source_database_id"))

        database_id = UUID(d.pop("database_id"))

        base_sha = d.pop("base_sha")

        head_sha = d.pop("head_sha")

        status = check_postgres_migration_rehearsal_status(d.pop("status"))

        step = d.pop("step")

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        expires_at = datetime.datetime.fromisoformat(d.pop("expires_at"))

        tested_postgres_major = d.pop("tested_postgres_major", UNSET)

        code = d.pop("code", UNSET)

        sqlstate = d.pop("sqlstate", UNSET)

        _base_smoke = d.pop("base_smoke", UNSET)
        base_smoke: PostgresMigrationSmoke | Unset
        if isinstance(_base_smoke, Unset):
            base_smoke = UNSET
        else:
            base_smoke = PostgresMigrationSmoke.from_dict(_base_smoke)

        _head_smoke = d.pop("head_smoke", UNSET)
        head_smoke: PostgresMigrationSmoke | Unset
        if isinstance(_head_smoke, Unset):
            head_smoke = UNSET
        else:
            head_smoke = PostgresMigrationSmoke.from_dict(_head_smoke)

        _cleaned_at = d.pop("cleaned_at", UNSET)
        cleaned_at: datetime.datetime | Unset
        if isinstance(_cleaned_at, Unset):
            cleaned_at = UNSET
        else:
            cleaned_at = datetime.datetime.fromisoformat(_cleaned_at)

        postgres_migration_rehearsal = cls(
            run_id=run_id,
            app_id=app_id,
            source_database_id=source_database_id,
            database_id=database_id,
            base_sha=base_sha,
            head_sha=head_sha,
            status=status,
            step=step,
            created_at=created_at,
            expires_at=expires_at,
            tested_postgres_major=tested_postgres_major,
            code=code,
            sqlstate=sqlstate,
            base_smoke=base_smoke,
            head_smoke=head_smoke,
            cleaned_at=cleaned_at,
        )

        postgres_migration_rehearsal.additional_properties = d
        return postgres_migration_rehearsal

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
