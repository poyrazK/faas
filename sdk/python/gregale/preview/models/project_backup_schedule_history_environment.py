from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.project_environment_backup_workload import ProjectEnvironmentBackupWorkload


T = TypeVar("T", bound="ProjectBackupScheduleHistoryEnvironment")


@_attrs_define
class ProjectBackupScheduleHistoryEnvironment:
    """Environment and workload identities captured by the review."""

    environment: str
    environment_id: UUID
    workloads: list[ProjectEnvironmentBackupWorkload]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        environment = self.environment

        environment_id = str(self.environment_id)

        workloads = []
        for workloads_item_data in self.workloads:
            workloads_item = workloads_item_data.to_dict()
            workloads.append(workloads_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "environment": environment,
                "environment_id": environment_id,
                "workloads": workloads,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_environment_backup_workload import ProjectEnvironmentBackupWorkload

        d = dict(src_dict)
        environment = d.pop("environment")

        environment_id = UUID(d.pop("environment_id"))

        workloads = []
        _workloads = d.pop("workloads")
        for workloads_item_data in _workloads:
            workloads_item = ProjectEnvironmentBackupWorkload.from_dict(workloads_item_data)

            workloads.append(workloads_item)

        project_backup_schedule_history_environment = cls(
            environment=environment,
            environment_id=environment_id,
            workloads=workloads,
        )

        project_backup_schedule_history_environment.additional_properties = d
        return project_backup_schedule_history_environment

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
