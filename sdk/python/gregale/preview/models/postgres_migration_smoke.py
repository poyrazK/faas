from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.postgres_migration_smoke_status import PostgresMigrationSmokeStatus, check_postgres_migration_smoke_status
from ..types import UNSET, Unset

T = TypeVar("T", bound="PostgresMigrationSmoke")


@_attrs_define
class PostgresMigrationSmoke:
    """Outcome of one release's smoke query without the SQL or query results."""

    status: PostgresMigrationSmokeStatus
    code: str | Unset = UNSET
    sqlstate: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        code = self.code

        sqlstate = self.sqlstate

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
            }
        )
        if code is not UNSET:
            field_dict["code"] = code
        if sqlstate is not UNSET:
            field_dict["sqlstate"] = sqlstate

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        status = check_postgres_migration_smoke_status(d.pop("status"))

        code = d.pop("code", UNSET)

        sqlstate = d.pop("sqlstate", UNSET)

        postgres_migration_smoke = cls(
            status=status,
            code=code,
            sqlstate=sqlstate,
        )

        postgres_migration_smoke.additional_properties = d
        return postgres_migration_smoke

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
