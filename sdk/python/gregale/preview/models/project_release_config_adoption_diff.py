from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_release_config_adoption_diff_coverage import (
    ProjectReleaseConfigAdoptionDiffCoverage,
    check_project_release_config_adoption_diff_coverage,
)

if TYPE_CHECKING:
    from ..models.project_release_environment_config_change import ProjectReleaseEnvironmentConfigChange


T = TypeVar("T", bound="ProjectReleaseConfigAdoptionDiff")


@_attrs_define
class ProjectReleaseConfigAdoptionDiff:
    """Redacted changes to inherited environment keys from an observed older version to the latest published version."""

    from_version: int
    coverage: ProjectReleaseConfigAdoptionDiffCoverage
    changes: list[ProjectReleaseEnvironmentConfigChange]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        from_version = self.from_version

        coverage: str = self.coverage

        changes = []
        for changes_item_data in self.changes:
            changes_item = changes_item_data.to_dict()
            changes.append(changes_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "from_version": from_version,
                "coverage": coverage,
                "changes": changes,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_release_environment_config_change import ProjectReleaseEnvironmentConfigChange

        d = dict(src_dict)
        from_version = d.pop("from_version")

        coverage = check_project_release_config_adoption_diff_coverage(d.pop("coverage"))

        changes = []
        _changes = d.pop("changes")
        for changes_item_data in _changes:
            changes_item = ProjectReleaseEnvironmentConfigChange.from_dict(changes_item_data)

            changes.append(changes_item)

        project_release_config_adoption_diff = cls(
            from_version=from_version,
            coverage=coverage,
            changes=changes,
        )

        project_release_config_adoption_diff.additional_properties = d
        return project_release_config_adoption_diff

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
