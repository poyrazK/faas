from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.project_environment_backup_workload import ProjectEnvironmentBackupWorkload


T = TypeVar("T", bound="ProjectBackupScheduleFirstRunEnvironment")


@_attrs_define
class ProjectBackupScheduleFirstRunEnvironment:
    """The first backup's measured headroom for an affected environment."""

    environment: str
    environment_id: UUID
    workloads: list[ProjectEnvironmentBackupWorkload]
    policy_revision: int
    fresh_until: datetime.datetime | Unset = UNSET
    """Freshness deadline recorded in the reviewed plan."""
    projected_headroom_seconds: float | Unset = UNSET
    actual_headroom_seconds: float | Unset = UNSET
    """Signed time from successful verification completion to the reviewed deadline."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        environment = self.environment

        environment_id = str(self.environment_id)

        workloads = []
        for workloads_item_data in self.workloads:
            workloads_item = workloads_item_data.to_dict()
            workloads.append(workloads_item)

        policy_revision = self.policy_revision

        fresh_until: str | Unset = UNSET
        if not isinstance(self.fresh_until, Unset):
            fresh_until = self.fresh_until.isoformat()

        projected_headroom_seconds = self.projected_headroom_seconds

        actual_headroom_seconds = self.actual_headroom_seconds

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "environment": environment,
                "environment_id": environment_id,
                "workloads": workloads,
                "policy_revision": policy_revision,
            }
        )
        if fresh_until is not UNSET:
            field_dict["fresh_until"] = fresh_until
        if projected_headroom_seconds is not UNSET:
            field_dict["projected_headroom_seconds"] = projected_headroom_seconds
        if actual_headroom_seconds is not UNSET:
            field_dict["actual_headroom_seconds"] = actual_headroom_seconds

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

        policy_revision = d.pop("policy_revision")

        _fresh_until = d.pop("fresh_until", UNSET)
        fresh_until: datetime.datetime | Unset
        if isinstance(_fresh_until, Unset):
            fresh_until = UNSET
        else:
            fresh_until = datetime.datetime.fromisoformat(_fresh_until)

        projected_headroom_seconds = d.pop("projected_headroom_seconds", UNSET)

        actual_headroom_seconds = d.pop("actual_headroom_seconds", UNSET)

        project_backup_schedule_first_run_environment = cls(
            environment=environment,
            environment_id=environment_id,
            workloads=workloads,
            policy_revision=policy_revision,
            fresh_until=fresh_until,
            projected_headroom_seconds=projected_headroom_seconds,
            actual_headroom_seconds=actual_headroom_seconds,
        )

        project_backup_schedule_first_run_environment.additional_properties = d
        return project_backup_schedule_first_run_environment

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
