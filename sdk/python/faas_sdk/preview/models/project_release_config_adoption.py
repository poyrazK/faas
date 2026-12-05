from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_release_config_adoption_status import (
    ProjectReleaseConfigAdoptionStatus,
    check_project_release_config_adoption_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.project_release_config_adoption_diff import ProjectReleaseConfigAdoptionDiff
    from ..models.project_release_config_adoption_workload import ProjectReleaseConfigAdoptionWorkload


T = TypeVar("T", bound="ProjectReleaseConfigAdoption")


@_attrs_define
class ProjectReleaseConfigAdoption:
    """Plain configuration versions observed on currently running instances of the selected target graph."""

    status: ProjectReleaseConfigAdoptionStatus
    """The evidence status for adoption of the selected project configuration version."""
    workloads: list[ProjectReleaseConfigAdoptionWorkload]
    observed_at: datetime.datetime | Unset = UNSET
    latest_version: int | Unset = UNSET
    """Latest published version at observation time. Version zero is the initial empty configuration."""
    version_diffs: list[ProjectReleaseConfigAdoptionDiff] | Unset = UNSET
    """One redacted diff to the latest version for each older version still observed."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        workloads = []
        for workloads_item_data in self.workloads:
            workloads_item = workloads_item_data.to_dict()
            workloads.append(workloads_item)

        observed_at: str | Unset = UNSET
        if not isinstance(self.observed_at, Unset):
            observed_at = self.observed_at.isoformat()

        latest_version = self.latest_version

        version_diffs: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.version_diffs, Unset):
            version_diffs = []
            for version_diffs_item_data in self.version_diffs:
                version_diffs_item = version_diffs_item_data.to_dict()
                version_diffs.append(version_diffs_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "workloads": workloads,
            }
        )
        if observed_at is not UNSET:
            field_dict["observed_at"] = observed_at
        if latest_version is not UNSET:
            field_dict["latest_version"] = latest_version
        if version_diffs is not UNSET:
            field_dict["version_diffs"] = version_diffs

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_release_config_adoption_diff import ProjectReleaseConfigAdoptionDiff
        from ..models.project_release_config_adoption_workload import ProjectReleaseConfigAdoptionWorkload

        d = dict(src_dict)
        status = check_project_release_config_adoption_status(d.pop("status"))

        workloads = []
        _workloads = d.pop("workloads")
        for workloads_item_data in _workloads:
            workloads_item = ProjectReleaseConfigAdoptionWorkload.from_dict(workloads_item_data)

            workloads.append(workloads_item)

        _observed_at = d.pop("observed_at", UNSET)
        observed_at: datetime.datetime | Unset
        if isinstance(_observed_at, Unset):
            observed_at = UNSET
        else:
            observed_at = datetime.datetime.fromisoformat(_observed_at)

        latest_version = d.pop("latest_version", UNSET)

        _version_diffs = d.pop("version_diffs", UNSET)
        version_diffs: list[ProjectReleaseConfigAdoptionDiff] | Unset = UNSET
        if _version_diffs is not UNSET:
            version_diffs = []
            for version_diffs_item_data in _version_diffs:
                version_diffs_item = ProjectReleaseConfigAdoptionDiff.from_dict(version_diffs_item_data)

                version_diffs.append(version_diffs_item)

        project_release_config_adoption = cls(
            status=status,
            workloads=workloads,
            observed_at=observed_at,
            latest_version=latest_version,
            version_diffs=version_diffs,
        )

        project_release_config_adoption.additional_properties = d
        return project_release_config_adoption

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
