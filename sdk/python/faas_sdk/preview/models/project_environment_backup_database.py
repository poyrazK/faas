from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.managed_postgres_backup_check import ManagedPostgresBackupCheck
    from ..models.project_environment_backup_refresh_status import ProjectEnvironmentBackupRefreshStatus
    from ..models.project_environment_backup_schedule_timing import ProjectEnvironmentBackupScheduleTiming
    from ..models.project_promotion_recovery_binding import ProjectPromotionRecoveryBinding


T = TypeVar("T", bound="ProjectEnvironmentBackupDatabase")


@_attrs_define
class ProjectEnvironmentBackupDatabase:
    """A bound database and the verification evidence used by its environment."""

    backup_check: ManagedPostgresBackupCheck
    """Recorded portable backup freshness evidence for the latest delivery."""
    bindings: list[ProjectPromotionRecoveryBinding]
    refresh_plan_available: bool | Unset = UNSET
    refresh: ProjectEnvironmentBackupRefreshStatus | Unset = UNSET
    """The environment's latest refresh status for a dependent PostgreSQL database."""
    schedule_timing: ProjectEnvironmentBackupScheduleTiming | Unset = UNSET
    """The schedule's projected position relative to the current verification deadline."""
    delivery_error_code: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        backup_check = self.backup_check.to_dict()

        bindings = []
        for bindings_item_data in self.bindings:
            bindings_item = bindings_item_data.to_dict()
            bindings.append(bindings_item)

        refresh_plan_available = self.refresh_plan_available

        refresh: dict[str, Any] | Unset = UNSET
        if not isinstance(self.refresh, Unset):
            refresh = self.refresh.to_dict()

        schedule_timing: dict[str, Any] | Unset = UNSET
        if not isinstance(self.schedule_timing, Unset):
            schedule_timing = self.schedule_timing.to_dict()

        delivery_error_code = self.delivery_error_code

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "backup_check": backup_check,
                "bindings": bindings,
            }
        )
        if refresh_plan_available is not UNSET:
            field_dict["refresh_plan_available"] = refresh_plan_available
        if refresh is not UNSET:
            field_dict["refresh"] = refresh
        if schedule_timing is not UNSET:
            field_dict["schedule_timing"] = schedule_timing
        if delivery_error_code is not UNSET:
            field_dict["delivery_error_code"] = delivery_error_code

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.managed_postgres_backup_check import ManagedPostgresBackupCheck
        from ..models.project_environment_backup_refresh_status import ProjectEnvironmentBackupRefreshStatus
        from ..models.project_environment_backup_schedule_timing import ProjectEnvironmentBackupScheduleTiming
        from ..models.project_promotion_recovery_binding import ProjectPromotionRecoveryBinding

        d = dict(src_dict)
        backup_check = ManagedPostgresBackupCheck.from_dict(d.pop("backup_check"))

        bindings = []
        _bindings = d.pop("bindings")
        for bindings_item_data in _bindings:
            bindings_item = ProjectPromotionRecoveryBinding.from_dict(bindings_item_data)

            bindings.append(bindings_item)

        refresh_plan_available = d.pop("refresh_plan_available", UNSET)

        _refresh = d.pop("refresh", UNSET)
        refresh: ProjectEnvironmentBackupRefreshStatus | Unset
        if isinstance(_refresh, Unset):
            refresh = UNSET
        else:
            refresh = ProjectEnvironmentBackupRefreshStatus.from_dict(_refresh)

        _schedule_timing = d.pop("schedule_timing", UNSET)
        schedule_timing: ProjectEnvironmentBackupScheduleTiming | Unset
        if isinstance(_schedule_timing, Unset):
            schedule_timing = UNSET
        else:
            schedule_timing = ProjectEnvironmentBackupScheduleTiming.from_dict(_schedule_timing)

        delivery_error_code = d.pop("delivery_error_code", UNSET)

        project_environment_backup_database = cls(
            backup_check=backup_check,
            bindings=bindings,
            refresh_plan_available=refresh_plan_available,
            refresh=refresh,
            schedule_timing=schedule_timing,
            delivery_error_code=delivery_error_code,
        )

        project_environment_backup_database.additional_properties = d
        return project_environment_backup_database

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
