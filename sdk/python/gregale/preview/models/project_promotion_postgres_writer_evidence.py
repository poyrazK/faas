from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define

from ..models.project_promotion_postgres_writer_evidence_schema_version import (
    ProjectPromotionPostgresWriterEvidenceSchemaVersion,
    check_project_promotion_postgres_writer_evidence_schema_version,
)

T = TypeVar("T", bound="ProjectPromotionPostgresWriterEvidence")


@_attrs_define
class ProjectPromotionPostgresWriterEvidence:
    """Selects one migration and the exact retained pull request commit pair."""

    schema_version: ProjectPromotionPostgresWriterEvidenceSchemaVersion
    app: str
    pr: int
    migration: str
    base_sha: str
    head_sha: str

    def to_dict(self) -> dict[str, Any]:
        schema_version: int = self.schema_version

        app = self.app

        pr = self.pr

        migration = self.migration

        base_sha = self.base_sha

        head_sha = self.head_sha

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "schema_version": schema_version,
                "app": app,
                "pr": pr,
                "migration": migration,
                "base_sha": base_sha,
                "head_sha": head_sha,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        schema_version = check_project_promotion_postgres_writer_evidence_schema_version(d.pop("schema_version"))

        app = d.pop("app")

        pr = d.pop("pr")

        migration = d.pop("migration")

        base_sha = d.pop("base_sha")

        head_sha = d.pop("head_sha")

        project_promotion_postgres_writer_evidence = cls(
            schema_version=schema_version,
            app=app,
            pr=pr,
            migration=migration,
            base_sha=base_sha,
            head_sha=head_sha,
        )

        return project_promotion_postgres_writer_evidence
