from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.dev_postgres_response_binding_state import (
    DevPostgresResponseBindingState,
    check_dev_postgres_response_binding_state,
)
from ..models.dev_postgres_response_state import DevPostgresResponseState, check_dev_postgres_response_state
from ..types import UNSET, Unset

T = TypeVar("T", bound="DevPostgresResponse")


@_attrs_define
class DevPostgresResponse:
    """Safe receipt for the isolated developer database and its app binding. Credentials are injected into DATABASE_URL and
    never returned.

    """

    database_id: str
    name: str
    state: DevPostgresResponseState
    binding_id: str
    binding_state: DevPostgresResponseBindingState
    environment_key: str
    migration_environment_key: str | Unset = UNSET
    """The release-only migration credential the database is also bound to. Absent from a control plane that binds
    none."""
    source_database_id: str | Unset = UNSET
    """The managed database this one is a copy of. Absent when it is not a copy."""
    copied_at: datetime.datetime | Unset = UNSET
    """The point in time the copy holds. Absent when it is not a copy."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        database_id = self.database_id

        name = self.name

        state: str = self.state

        binding_id = self.binding_id

        binding_state: str = self.binding_state

        environment_key = self.environment_key

        migration_environment_key = self.migration_environment_key

        source_database_id = self.source_database_id

        copied_at: str | Unset = UNSET
        if not isinstance(self.copied_at, Unset):
            copied_at = self.copied_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "database_id": database_id,
                "name": name,
                "state": state,
                "binding_id": binding_id,
                "binding_state": binding_state,
                "environment_key": environment_key,
            }
        )
        if migration_environment_key is not UNSET:
            field_dict["migration_environment_key"] = migration_environment_key
        if source_database_id is not UNSET:
            field_dict["source_database_id"] = source_database_id
        if copied_at is not UNSET:
            field_dict["copied_at"] = copied_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        database_id = d.pop("database_id")

        name = d.pop("name")

        state = check_dev_postgres_response_state(d.pop("state"))

        binding_id = d.pop("binding_id")

        binding_state = check_dev_postgres_response_binding_state(d.pop("binding_state"))

        environment_key = d.pop("environment_key")

        migration_environment_key = d.pop("migration_environment_key", UNSET)

        source_database_id = d.pop("source_database_id", UNSET)

        _copied_at = d.pop("copied_at", UNSET)
        copied_at: datetime.datetime | Unset
        if isinstance(_copied_at, Unset):
            copied_at = UNSET
        else:
            copied_at = datetime.datetime.fromisoformat(_copied_at)

        dev_postgres_response = cls(
            database_id=database_id,
            name=name,
            state=state,
            binding_id=binding_id,
            binding_state=binding_state,
            environment_key=environment_key,
            migration_environment_key=migration_environment_key,
            source_database_id=source_database_id,
            copied_at=copied_at,
        )

        dev_postgres_response.additional_properties = d
        return dev_postgres_response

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
