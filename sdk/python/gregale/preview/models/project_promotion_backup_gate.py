from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_promotion_backup_gate_status import (
    ProjectPromotionBackupGateStatus,
    check_project_promotion_backup_gate_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.project_promotion_backup_blocker import ProjectPromotionBackupBlocker
    from ..models.project_promotion_backup_policy import ProjectPromotionBackupPolicy


T = TypeVar("T", bound="ProjectPromotionBackupGate")


@_attrs_define
class ProjectPromotionBackupGate:
    """Refused promotion admission with optional authorized database details."""

    policy: ProjectPromotionBackupPolicy
    """An environment's revisioned portable backup requirement for new promotion admissions."""
    status: ProjectPromotionBackupGateStatus
    blockers: list[ProjectPromotionBackupBlocker] | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        policy = self.policy.to_dict()

        status: str = self.status

        blockers: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.blockers, Unset):
            blockers = []
            for blockers_item_data in self.blockers:
                blockers_item = blockers_item_data.to_dict()
                blockers.append(blockers_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "policy": policy,
                "status": status,
            }
        )
        if blockers is not UNSET:
            field_dict["blockers"] = blockers

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_promotion_backup_blocker import ProjectPromotionBackupBlocker
        from ..models.project_promotion_backup_policy import ProjectPromotionBackupPolicy

        d = dict(src_dict)
        policy = ProjectPromotionBackupPolicy.from_dict(d.pop("policy"))

        status = check_project_promotion_backup_gate_status(d.pop("status"))

        _blockers = d.pop("blockers", UNSET)
        blockers: list[ProjectPromotionBackupBlocker] | Unset = UNSET
        if _blockers is not UNSET:
            blockers = []
            for blockers_item_data in _blockers:
                blockers_item = ProjectPromotionBackupBlocker.from_dict(blockers_item_data)

                blockers.append(blockers_item)

        project_promotion_backup_gate = cls(
            policy=policy,
            status=status,
            blockers=blockers,
        )

        project_promotion_backup_gate.additional_properties = d
        return project_promotion_backup_gate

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
