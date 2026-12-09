from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="ProjectEnvironmentBackupBatchPlanArgs")


@_attrs_define
class ProjectEnvironmentBackupBatchPlanArgs:
    """The project and environment inputs used to inspect backup freshness."""

    project: str
    environment: str
    include_at_risk: bool | Unset = UNSET
    """Include passing backups eligible for early refresh."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        project = self.project

        environment = self.environment

        include_at_risk = self.include_at_risk

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "project": project,
                "environment": environment,
            }
        )
        if include_at_risk is not UNSET:
            field_dict["include_at_risk"] = include_at_risk

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        project = d.pop("project")

        environment = d.pop("environment")

        include_at_risk = d.pop("include_at_risk", UNSET)

        project_environment_backup_batch_plan_args = cls(
            project=project,
            environment=environment,
            include_at_risk=include_at_risk,
        )

        project_environment_backup_batch_plan_args.additional_properties = d
        return project_environment_backup_batch_plan_args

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
