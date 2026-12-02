from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.project_environment_backup_batch_database import ProjectEnvironmentBackupBatchDatabase
    from ..models.project_environment_backup_workload import ProjectEnvironmentBackupWorkload
    from ..models.project_promotion_backup_policy import ProjectPromotionBackupPolicy


T = TypeVar("T", bound="ProjectEnvironmentBackupBatchPlan")


@_attrs_define
class ProjectEnvironmentBackupBatchPlan:
    batch_id: UUID
    plan_digest: str
    project_slug: str
    project_id: UUID
    environment: str
    environment_id: UUID
    policy: ProjectPromotionBackupPolicy
    """An environment's revisioned portable backup requirement for new promotion admissions."""
    workloads: list[ProjectEnvironmentBackupWorkload]
    databases: list[ProjectEnvironmentBackupBatchDatabase]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        batch_id = str(self.batch_id)

        plan_digest = self.plan_digest

        project_slug = self.project_slug

        project_id = str(self.project_id)

        environment = self.environment

        environment_id = str(self.environment_id)

        policy = self.policy.to_dict()

        workloads = []
        for workloads_item_data in self.workloads:
            workloads_item = workloads_item_data.to_dict()
            workloads.append(workloads_item)

        databases = []
        for databases_item_data in self.databases:
            databases_item = databases_item_data.to_dict()
            databases.append(databases_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "batch_id": batch_id,
                "plan_digest": plan_digest,
                "project_slug": project_slug,
                "project_id": project_id,
                "environment": environment,
                "environment_id": environment_id,
                "policy": policy,
                "workloads": workloads,
                "databases": databases,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_environment_backup_batch_database import ProjectEnvironmentBackupBatchDatabase
        from ..models.project_environment_backup_workload import ProjectEnvironmentBackupWorkload
        from ..models.project_promotion_backup_policy import ProjectPromotionBackupPolicy

        d = dict(src_dict)
        batch_id = UUID(d.pop("batch_id"))

        plan_digest = d.pop("plan_digest")

        project_slug = d.pop("project_slug")

        project_id = UUID(d.pop("project_id"))

        environment = d.pop("environment")

        environment_id = UUID(d.pop("environment_id"))

        policy = ProjectPromotionBackupPolicy.from_dict(d.pop("policy"))

        workloads = []
        _workloads = d.pop("workloads")
        for workloads_item_data in _workloads:
            workloads_item = ProjectEnvironmentBackupWorkload.from_dict(workloads_item_data)

            workloads.append(workloads_item)

        databases = []
        _databases = d.pop("databases")
        for databases_item_data in _databases:
            databases_item = ProjectEnvironmentBackupBatchDatabase.from_dict(databases_item_data)

            databases.append(databases_item)

        project_environment_backup_batch_plan = cls(
            batch_id=batch_id,
            plan_digest=plan_digest,
            project_slug=project_slug,
            project_id=project_id,
            environment=environment,
            environment_id=environment_id,
            policy=policy,
            workloads=workloads,
            databases=databases,
        )

        project_environment_backup_batch_plan.additional_properties = d
        return project_environment_backup_batch_plan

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
