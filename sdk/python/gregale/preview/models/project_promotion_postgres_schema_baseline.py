from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define

T = TypeVar("T", bound="ProjectPromotionPostgresSchemaBaseline")


@_attrs_define
class ProjectPromotionPostgresSchemaBaseline:
    """Reviewed version 1 public schema digest for one database."""

    database_id: UUID
    sha256: str

    def to_dict(self) -> dict[str, Any]:
        database_id = str(self.database_id)

        sha256 = self.sha256

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "database_id": database_id,
                "sha256": sha256,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        database_id = UUID(d.pop("database_id"))

        sha256 = d.pop("sha256")

        project_promotion_postgres_schema_baseline = cls(
            database_id=database_id,
            sha256=sha256,
        )

        return project_promotion_postgres_schema_baseline
