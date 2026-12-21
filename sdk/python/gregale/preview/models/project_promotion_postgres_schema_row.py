from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_promotion_postgres_schema_row_status import (
    ProjectPromotionPostgresSchemaRowStatus,
    check_project_promotion_postgres_schema_row_status,
)

T = TypeVar("T", bound="ProjectPromotionPostgresSchemaRow")


@_attrs_define
class ProjectPromotionPostgresSchemaRow:
    """Schema verdict for one destination or expected database."""

    database_id: UUID
    status: ProjectPromotionPostgresSchemaRowStatus
    code: str
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        database_id = str(self.database_id)

        status: str = self.status

        code = self.code

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "database_id": database_id,
                "status": status,
                "code": code,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        database_id = UUID(d.pop("database_id"))

        status = check_project_promotion_postgres_schema_row_status(d.pop("status"))

        code = d.pop("code")

        project_promotion_postgres_schema_row = cls(
            database_id=database_id,
            status=status,
            code=code,
        )

        project_promotion_postgres_schema_row.additional_properties = d
        return project_promotion_postgres_schema_row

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
