from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.project_environment_deletion_resource import ProjectEnvironmentDeletionResource


T = TypeVar("T", bound="ProjectEnvironmentDeletionPlan")


@_attrs_define
class ProjectEnvironmentDeletionPlan:
    """Managed data that deleting the environment permanently removes. Returned only for include=deletion."""

    databases: list[ProjectEnvironmentDeletionResource]
    buckets: list[ProjectEnvironmentDeletionResource]
    branch_copies: bool | Unset = UNSET
    """Set for a branch, whose own copies of databases and buckets are deleted with it."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        databases = []
        for databases_item_data in self.databases:
            databases_item = databases_item_data.to_dict()
            databases.append(databases_item)

        buckets = []
        for buckets_item_data in self.buckets:
            buckets_item = buckets_item_data.to_dict()
            buckets.append(buckets_item)

        branch_copies = self.branch_copies

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "databases": databases,
                "buckets": buckets,
            }
        )
        if branch_copies is not UNSET:
            field_dict["branch_copies"] = branch_copies

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_environment_deletion_resource import ProjectEnvironmentDeletionResource

        d = dict(src_dict)
        databases = []
        _databases = d.pop("databases")
        for databases_item_data in _databases:
            databases_item = ProjectEnvironmentDeletionResource.from_dict(databases_item_data)

            databases.append(databases_item)

        buckets = []
        _buckets = d.pop("buckets")
        for buckets_item_data in _buckets:
            buckets_item = ProjectEnvironmentDeletionResource.from_dict(buckets_item_data)

            buckets.append(buckets_item)

        branch_copies = d.pop("branch_copies", UNSET)

        project_environment_deletion_plan = cls(
            databases=databases,
            buckets=buckets,
            branch_copies=branch_copies,
        )

        project_environment_deletion_plan.additional_properties = d
        return project_environment_deletion_plan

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
