from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_release_activation_impact_coverage import (
    ProjectReleaseActivationImpactCoverage,
    check_project_release_activation_impact_coverage,
)

if TYPE_CHECKING:
    from ..models.project_release_impact_workload import ProjectReleaseImpactWorkload


T = TypeVar("T", bound="ProjectReleaseActivationImpact")


@_attrs_define
class ProjectReleaseActivationImpact:
    """Observed review findings for the selected comparison and coverage of the underlying workload evidence."""

    coverage: ProjectReleaseActivationImpactCoverage
    """ Overall coverage of the reported checks, including project membership evidence. """
    finding_count: int
    """ Total confirmed breaking API changes, PostgreSQL switches, and failed or timed-out target release tasks. """
    workloads: list[ProjectReleaseImpactWorkload]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        coverage: str = self.coverage

        finding_count = self.finding_count

        workloads = []
        for workloads_item_data in self.workloads:
            workloads_item = workloads_item_data.to_dict()
            workloads.append(workloads_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "coverage": coverage,
                "finding_count": finding_count,
                "workloads": workloads,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_release_impact_workload import (
            ProjectReleaseImpactWorkload,
        )

        d = dict(src_dict)
        coverage = check_project_release_activation_impact_coverage(d.pop("coverage"))

        finding_count = d.pop("finding_count")

        workloads = []
        _workloads = d.pop("workloads")
        for workloads_item_data in _workloads:
            workloads_item = ProjectReleaseImpactWorkload.from_dict(workloads_item_data)

            workloads.append(workloads_item)

        project_release_activation_impact = cls(
            coverage=coverage,
            finding_count=finding_count,
            workloads=workloads,
        )

        project_release_activation_impact.additional_properties = d
        return project_release_activation_impact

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
