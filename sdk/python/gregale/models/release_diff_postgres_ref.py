from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="ReleaseDiffPostgresRef")


@_attrs_define
class ReleaseDiffPostgresRef:
    """Public metadata of a delivered PostgreSQL binding."""

    database_id: UUID
    access: str
    database_name: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        database_id = str(self.database_id)

        access = self.access

        database_name = self.database_name

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "database_id": database_id,
                "access": access,
            }
        )
        if database_name is not UNSET:
            field_dict["database_name"] = database_name

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        database_id = UUID(d.pop("database_id"))

        access = d.pop("access")

        database_name = d.pop("database_name", UNSET)

        release_diff_postgres_ref = cls(
            database_id=database_id,
            access=access,
            database_name=database_name,
        )

        release_diff_postgres_ref.additional_properties = d
        return release_diff_postgres_ref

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
