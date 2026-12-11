from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="DevPostgresLocalLoginResponse")


@_attrs_define
class DevPostgresLocalLoginResponse:
    """A local login on a developer database. The URLs are returned once."""

    id: str
    database_id: str
    expires_at: datetime.datetime
    database_url: str
    """A read_write login, as the session app's DATABASE_URL."""
    migration_database_url: str
    """A login that can change the schema, as the session app's MIGRATION_DATABASE_URL."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = self.id

        database_id = self.database_id

        expires_at = self.expires_at.isoformat()

        database_url = self.database_url

        migration_database_url = self.migration_database_url

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "database_id": database_id,
                "expires_at": expires_at,
                "database_url": database_url,
                "migration_database_url": migration_database_url,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        id = d.pop("id")

        database_id = d.pop("database_id")

        expires_at = datetime.datetime.fromisoformat(d.pop("expires_at"))

        database_url = d.pop("database_url")

        migration_database_url = d.pop("migration_database_url")

        dev_postgres_local_login_response = cls(
            id=id,
            database_id=database_id,
            expires_at=expires_at,
            database_url=database_url,
            migration_database_url=migration_database_url,
        )

        dev_postgres_local_login_response.additional_properties = d
        return dev_postgres_local_login_response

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
