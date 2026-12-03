from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_release_impact_evidence import ProjectReleaseImpactEvidence, check_project_release_impact_evidence

if TYPE_CHECKING:
    from ..models.project_release_effective_config_diff import ProjectReleaseEffectiveConfigDiff


T = TypeVar("T", bound="ProjectReleaseEffectiveConfigSummary")


@_attrs_define
class ProjectReleaseEffectiveConfigSummary:
    """Net plain-input comparisons for authorized workloads in the captured graph."""

    coverage: ProjectReleaseImpactEvidence
    """ Availability and applicability of the captured evidence for an individual check. """
    workloads: list[ProjectReleaseEffectiveConfigDiff]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        coverage: str = self.coverage

        workloads = []
        for workloads_item_data in self.workloads:
            workloads_item = workloads_item_data.to_dict()
            workloads.append(workloads_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "coverage": coverage,
                "workloads": workloads,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_release_effective_config_diff import ProjectReleaseEffectiveConfigDiff

        d = dict(src_dict)
        coverage = check_project_release_impact_evidence(d.pop("coverage"))

        workloads = []
        _workloads = d.pop("workloads")
        for workloads_item_data in _workloads:
            workloads_item = ProjectReleaseEffectiveConfigDiff.from_dict(workloads_item_data)

            workloads.append(workloads_item)

        project_release_effective_config_summary = cls(
            coverage=coverage,
            workloads=workloads,
        )

        project_release_effective_config_summary.additional_properties = d
        return project_release_effective_config_summary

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
