from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.postgres_migration_traffic_sample_status import (
    PostgresMigrationTrafficSampleStatus,
    check_postgres_migration_traffic_sample_status,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="PostgresMigrationTrafficSample")


@_attrs_define
class PostgresMigrationTrafficSample:
    """Sanitized observation from a single runtime-role statement."""

    status: PostgresMigrationTrafficSampleStatus
    duration_ms: int
    lock_wait_observed: bool
    blocked_by_migration: bool
    sqlstate: str | Unset = UNSET
    """PostgreSQL SQLSTATE when returned by the server."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        duration_ms = self.duration_ms

        lock_wait_observed = self.lock_wait_observed

        blocked_by_migration = self.blocked_by_migration

        sqlstate = self.sqlstate

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "duration_ms": duration_ms,
                "lock_wait_observed": lock_wait_observed,
                "blocked_by_migration": blocked_by_migration,
            }
        )
        if sqlstate is not UNSET:
            field_dict["sqlstate"] = sqlstate

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        status = check_postgres_migration_traffic_sample_status(d.pop("status"))

        duration_ms = d.pop("duration_ms")

        lock_wait_observed = d.pop("lock_wait_observed")

        blocked_by_migration = d.pop("blocked_by_migration")

        sqlstate = d.pop("sqlstate", UNSET)

        postgres_migration_traffic_sample = cls(
            status=status,
            duration_ms=duration_ms,
            lock_wait_observed=lock_wait_observed,
            blocked_by_migration=blocked_by_migration,
            sqlstate=sqlstate,
        )

        postgres_migration_traffic_sample.additional_properties = d
        return postgres_migration_traffic_sample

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
