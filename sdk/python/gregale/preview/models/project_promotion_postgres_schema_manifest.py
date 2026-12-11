from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define

from ..models.project_promotion_postgres_schema_manifest_schema_version import (
    ProjectPromotionPostgresSchemaManifestSchemaVersion,
    check_project_promotion_postgres_schema_manifest_schema_version,
)

if TYPE_CHECKING:
    from ..models.project_promotion_postgres_schema_baseline import ProjectPromotionPostgresSchemaBaseline


T = TypeVar("T", bound="ProjectPromotionPostgresSchemaManifest")


@_attrs_define
class ProjectPromotionPostgresSchemaManifest:
    """Reviewed SHA-256 digests for the complete destination managed PostgreSQL inventory."""

    schema_version: ProjectPromotionPostgresSchemaManifestSchemaVersion
    project_id: UUID
    environment_id: UUID
    databases: list[ProjectPromotionPostgresSchemaBaseline]

    def to_dict(self) -> dict[str, Any]:
        schema_version: int = self.schema_version

        project_id = str(self.project_id)

        environment_id = str(self.environment_id)

        databases = []
        for databases_item_data in self.databases:
            databases_item = databases_item_data.to_dict()
            databases.append(databases_item)

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "schema_version": schema_version,
                "project_id": project_id,
                "environment_id": environment_id,
                "databases": databases,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_promotion_postgres_schema_baseline import ProjectPromotionPostgresSchemaBaseline

        d = dict(src_dict)
        schema_version = check_project_promotion_postgres_schema_manifest_schema_version(d.pop("schema_version"))

        project_id = UUID(d.pop("project_id"))

        environment_id = UUID(d.pop("environment_id"))

        databases = []
        _databases = d.pop("databases")
        for databases_item_data in _databases:
            databases_item = ProjectPromotionPostgresSchemaBaseline.from_dict(databases_item_data)

            databases.append(databases_item)

        project_promotion_postgres_schema_manifest = cls(
            schema_version=schema_version,
            project_id=project_id,
            environment_id=environment_id,
            databases=databases,
        )

        return project_promotion_postgres_schema_manifest
