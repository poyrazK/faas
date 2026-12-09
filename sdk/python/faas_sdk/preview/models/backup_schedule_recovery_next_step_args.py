from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="BackupScheduleRecoveryNextStepArgs")


@_attrs_define
class BackupScheduleRecoveryNextStepArgs:
    """The API or MCP arguments for following up a reviewed first-run recovery."""

    project: str
    plan_id: UUID
    database: UUID
    check_promotion: bool | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        project = self.project

        plan_id = str(self.plan_id)

        database = str(self.database)

        check_promotion = self.check_promotion

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "project": project,
                "plan_id": plan_id,
                "database": database,
            }
        )
        if check_promotion is not UNSET:
            field_dict["check_promotion"] = check_promotion

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        project = d.pop("project")

        plan_id = UUID(d.pop("plan_id"))

        database = UUID(d.pop("database"))

        check_promotion = d.pop("check_promotion", UNSET)

        backup_schedule_recovery_next_step_args = cls(
            project=project,
            plan_id=plan_id,
            database=database,
            check_promotion=check_promotion,
        )

        backup_schedule_recovery_next_step_args.additional_properties = d
        return backup_schedule_recovery_next_step_args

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
