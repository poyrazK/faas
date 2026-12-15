from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_promotion_backup_receipt_status import (
    ProjectPromotionBackupReceiptStatus,
    check_project_promotion_backup_receipt_status,
)

if TYPE_CHECKING:
    from ..models.project_promotion_backup_policy import ProjectPromotionBackupPolicy
    from ..models.project_promotion_backup_receipt_database import ProjectPromotionBackupReceiptDatabase


T = TypeVar("T", bound="ProjectPromotionBackupReceipt")


@_attrs_define
class ProjectPromotionBackupReceipt:
    """Recorded portable backup evidence from promotion admission. Visible with PostgreSQL read access."""

    environment_id: UUID
    policy: ProjectPromotionBackupPolicy
    """An environment's revisioned portable backup requirement for new promotion admissions."""
    status: ProjectPromotionBackupReceiptStatus
    evaluated_at: datetime.datetime
    databases: list[ProjectPromotionBackupReceiptDatabase]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        environment_id = str(self.environment_id)

        policy = self.policy.to_dict()

        status: str = self.status

        evaluated_at = self.evaluated_at.isoformat()

        databases = []
        for databases_item_data in self.databases:
            databases_item = databases_item_data.to_dict()
            databases.append(databases_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "environment_id": environment_id,
                "policy": policy,
                "status": status,
                "evaluated_at": evaluated_at,
                "databases": databases,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_promotion_backup_policy import ProjectPromotionBackupPolicy
        from ..models.project_promotion_backup_receipt_database import ProjectPromotionBackupReceiptDatabase

        d = dict(src_dict)
        environment_id = UUID(d.pop("environment_id"))

        policy = ProjectPromotionBackupPolicy.from_dict(d.pop("policy"))

        status = check_project_promotion_backup_receipt_status(d.pop("status"))

        evaluated_at = datetime.datetime.fromisoformat(d.pop("evaluated_at"))

        databases = []
        _databases = d.pop("databases")
        for databases_item_data in _databases:
            databases_item = ProjectPromotionBackupReceiptDatabase.from_dict(databases_item_data)

            databases.append(databases_item)

        project_promotion_backup_receipt = cls(
            environment_id=environment_id,
            policy=policy,
            status=status,
            evaluated_at=evaluated_at,
            databases=databases,
        )

        project_promotion_backup_receipt.additional_properties = d
        return project_promotion_backup_receipt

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
