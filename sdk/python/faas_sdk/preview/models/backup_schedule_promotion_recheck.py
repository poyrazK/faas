from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.backup_schedule_promotion_recheck_status import (
    BackupSchedulePromotionRecheckStatus,
    check_backup_schedule_promotion_recheck_status,
)

if TYPE_CHECKING:
    from ..models.backup_schedule_promotion_environment_check import BackupSchedulePromotionEnvironmentCheck


T = TypeVar("T", bound="BackupSchedulePromotionRecheck")


@_attrs_define
class BackupSchedulePromotionRecheck:
    """Promotion backup policy verdicts re-evaluated after the recovery export."""

    status: BackupSchedulePromotionRecheckStatus
    """Blocked when a gate fails. Incomplete when a gate could not be evaluated and there is no confirmed blocker."""
    environments: list[BackupSchedulePromotionEnvironmentCheck]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        environments = []
        for environments_item_data in self.environments:
            environments_item = environments_item_data.to_dict()
            environments.append(environments_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "environments": environments,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.backup_schedule_promotion_environment_check import BackupSchedulePromotionEnvironmentCheck

        d = dict(src_dict)
        status = check_backup_schedule_promotion_recheck_status(d.pop("status"))

        environments = []
        _environments = d.pop("environments")
        for environments_item_data in _environments:
            environments_item = BackupSchedulePromotionEnvironmentCheck.from_dict(environments_item_data)

            environments.append(environments_item)

        backup_schedule_promotion_recheck = cls(
            status=status,
            environments=environments,
        )

        backup_schedule_promotion_recheck.additional_properties = d
        return backup_schedule_promotion_recheck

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
