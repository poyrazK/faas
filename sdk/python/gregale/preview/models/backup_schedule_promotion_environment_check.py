from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.backup_schedule_promotion_environment_check_status import (
    BackupSchedulePromotionEnvironmentCheckStatus,
    check_backup_schedule_promotion_environment_check_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.project_environment_backup_check_response import ProjectEnvironmentBackupCheckResponse


T = TypeVar("T", bound="BackupSchedulePromotionEnvironmentCheck")


@_attrs_define
class BackupSchedulePromotionEnvironmentCheck:
    """The rechecked backup evidence for one environment affected by the schedule."""

    environment: str
    environment_id: UUID
    """Environment identity from the reviewed plan."""
    status: BackupSchedulePromotionEnvironmentCheckStatus
    reason_code: str
    """Backup check code or the reason the environment could not be evaluated."""
    reviewed_database_bound: bool | Unset = UNSET
    """Whether the reviewed database is present in the current complete inventory."""
    backup_check: ProjectEnvironmentBackupCheckResponse | Unset = UNSET
    """Backup evidence and policy verdicts for an environment's live PostgreSQL bindings."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        environment = self.environment

        environment_id = str(self.environment_id)

        status: str = self.status

        reason_code = self.reason_code

        reviewed_database_bound = self.reviewed_database_bound

        backup_check: dict[str, Any] | Unset = UNSET
        if not isinstance(self.backup_check, Unset):
            backup_check = self.backup_check.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "environment": environment,
                "environment_id": environment_id,
                "status": status,
                "reason_code": reason_code,
            }
        )
        if reviewed_database_bound is not UNSET:
            field_dict["reviewed_database_bound"] = reviewed_database_bound
        if backup_check is not UNSET:
            field_dict["backup_check"] = backup_check

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_environment_backup_check_response import ProjectEnvironmentBackupCheckResponse

        d = dict(src_dict)
        environment = d.pop("environment")

        environment_id = UUID(d.pop("environment_id"))

        status = check_backup_schedule_promotion_environment_check_status(d.pop("status"))

        reason_code = d.pop("reason_code")

        reviewed_database_bound = d.pop("reviewed_database_bound", UNSET)

        _backup_check = d.pop("backup_check", UNSET)
        backup_check: ProjectEnvironmentBackupCheckResponse | Unset
        if isinstance(_backup_check, Unset):
            backup_check = UNSET
        else:
            backup_check = ProjectEnvironmentBackupCheckResponse.from_dict(_backup_check)

        backup_schedule_promotion_environment_check = cls(
            environment=environment,
            environment_id=environment_id,
            status=status,
            reason_code=reason_code,
            reviewed_database_bound=reviewed_database_bound,
            backup_check=backup_check,
        )

        backup_schedule_promotion_environment_check.additional_properties = d
        return backup_schedule_promotion_environment_check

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
