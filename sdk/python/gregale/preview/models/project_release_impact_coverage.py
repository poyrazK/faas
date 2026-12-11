from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_release_impact_evidence import ProjectReleaseImpactEvidence, check_project_release_impact_evidence

T = TypeVar("T", bound="ProjectReleaseImpactCoverage")


@_attrs_define
class ProjectReleaseImpactCoverage:
    """Evidence availability for each impact check on a project workload."""

    api_contract: ProjectReleaseImpactEvidence
    """Availability and applicability of the captured evidence for an individual check."""
    runtime_postgres: ProjectReleaseImpactEvidence
    """Availability and applicability of the captured evidence for an individual check."""
    migration_postgres: ProjectReleaseImpactEvidence
    """Availability and applicability of the captured evidence for an individual check."""
    release_task: ProjectReleaseImpactEvidence
    """Availability and applicability of the captured evidence for an individual check."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        api_contract: str = self.api_contract

        runtime_postgres: str = self.runtime_postgres

        migration_postgres: str = self.migration_postgres

        release_task: str = self.release_task

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "api_contract": api_contract,
                "runtime_postgres": runtime_postgres,
                "migration_postgres": migration_postgres,
                "release_task": release_task,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        api_contract = check_project_release_impact_evidence(d.pop("api_contract"))

        runtime_postgres = check_project_release_impact_evidence(d.pop("runtime_postgres"))

        migration_postgres = check_project_release_impact_evidence(d.pop("migration_postgres"))

        release_task = check_project_release_impact_evidence(d.pop("release_task"))

        project_release_impact_coverage = cls(
            api_contract=api_contract,
            runtime_postgres=runtime_postgres,
            migration_postgres=migration_postgres,
            release_task=release_task,
        )

        project_release_impact_coverage.additional_properties = d
        return project_release_impact_coverage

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
