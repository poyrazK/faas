from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define

T = TypeVar("T", bound="ProjectPromotionPostgresWriterSelection")


@_attrs_define
class ProjectPromotionPostgresWriterSelection:
    """Selects a tracked rehearsal and lets the preview resolve the expected commits from current releases."""

    app: str
    pr: int
    migration: str

    def to_dict(self) -> dict[str, Any]:
        app = self.app

        pr = self.pr

        migration = self.migration

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "app": app,
                "pr": pr,
                "migration": migration,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        app = d.pop("app")

        pr = d.pop("pr")

        migration = d.pop("migration")

        project_promotion_postgres_writer_selection = cls(
            app=app,
            pr=pr,
            migration=migration,
        )

        return project_promotion_postgres_writer_selection
