from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_promotion_postgres_recovery_status import (
    ProjectPromotionPostgresRecoveryStatus,
    check_project_promotion_postgres_recovery_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.project_promotion_recovery_database import ProjectPromotionRecoveryDatabase


T = TypeVar("T", bound="ProjectPromotionPostgresRecovery")


@_attrs_define
class ProjectPromotionPostgresRecovery:
    """Advisory recovery evidence for destination PostgreSQL bindings. The promotion identity and admission use their own
    checks.

    """

    environment: str
    evaluated_at: datetime.datetime
    max_age_seconds: float
    status: ProjectPromotionPostgresRecoveryStatus
    code: str
    databases: list[ProjectPromotionRecoveryDatabase]
    backup_max_age_seconds: float | Unset = UNSET
    """Requested portable backup capture age limit when portable backup evidence is available."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        environment = self.environment

        evaluated_at = self.evaluated_at.isoformat()

        max_age_seconds = self.max_age_seconds

        status: str = self.status

        code = self.code

        databases = []
        for databases_item_data in self.databases:
            databases_item = databases_item_data.to_dict()
            databases.append(databases_item)

        backup_max_age_seconds = self.backup_max_age_seconds

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "environment": environment,
                "evaluated_at": evaluated_at,
                "max_age_seconds": max_age_seconds,
                "status": status,
                "code": code,
                "databases": databases,
            }
        )
        if backup_max_age_seconds is not UNSET:
            field_dict["backup_max_age_seconds"] = backup_max_age_seconds

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_promotion_recovery_database import ProjectPromotionRecoveryDatabase

        d = dict(src_dict)
        environment = d.pop("environment")

        evaluated_at = datetime.datetime.fromisoformat(d.pop("evaluated_at"))

        max_age_seconds = d.pop("max_age_seconds")

        status = check_project_promotion_postgres_recovery_status(d.pop("status"))

        code = d.pop("code")

        databases = []
        _databases = d.pop("databases")
        for databases_item_data in _databases:
            databases_item = ProjectPromotionRecoveryDatabase.from_dict(databases_item_data)

            databases.append(databases_item)

        backup_max_age_seconds = d.pop("backup_max_age_seconds", UNSET)

        project_promotion_postgres_recovery = cls(
            environment=environment,
            evaluated_at=evaluated_at,
            max_age_seconds=max_age_seconds,
            status=status,
            code=code,
            databases=databases,
            backup_max_age_seconds=backup_max_age_seconds,
        )

        project_promotion_postgres_recovery.additional_properties = d
        return project_promotion_postgres_recovery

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
