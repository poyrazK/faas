from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_release_environment_config_diff_coverage import (
    ProjectReleaseEnvironmentConfigDiffCoverage,
    check_project_release_environment_config_diff_coverage,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.project_release_config_version import ProjectReleaseConfigVersion
    from ..models.project_release_environment_config_change import ProjectReleaseEnvironmentConfigChange


T = TypeVar("T", bound="ProjectReleaseEnvironmentConfigDiff")


@_attrs_define
class ProjectReleaseEnvironmentConfigDiff:
    """Published environment configuration versions and the keys changed between them."""

    coverage: ProjectReleaseEnvironmentConfigDiffCoverage
    changes: list[ProjectReleaseEnvironmentConfigChange]
    baseline: ProjectReleaseConfigVersion | Unset = UNSET
    """The version and publication time of an environment configuration snapshot."""
    target: ProjectReleaseConfigVersion | Unset = UNSET
    """The version and publication time of an environment configuration snapshot."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        coverage: str = self.coverage

        changes = []
        for changes_item_data in self.changes:
            changes_item = changes_item_data.to_dict()
            changes.append(changes_item)

        baseline: dict[str, Any] | Unset = UNSET
        if not isinstance(self.baseline, Unset):
            baseline = self.baseline.to_dict()

        target: dict[str, Any] | Unset = UNSET
        if not isinstance(self.target, Unset):
            target = self.target.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "coverage": coverage,
                "changes": changes,
            }
        )
        if baseline is not UNSET:
            field_dict["baseline"] = baseline
        if target is not UNSET:
            field_dict["target"] = target

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_release_config_version import ProjectReleaseConfigVersion
        from ..models.project_release_environment_config_change import ProjectReleaseEnvironmentConfigChange

        d = dict(src_dict)
        coverage = check_project_release_environment_config_diff_coverage(d.pop("coverage"))

        changes = []
        _changes = d.pop("changes")
        for changes_item_data in _changes:
            changes_item = ProjectReleaseEnvironmentConfigChange.from_dict(changes_item_data)

            changes.append(changes_item)

        _baseline = d.pop("baseline", UNSET)
        baseline: ProjectReleaseConfigVersion | Unset
        if isinstance(_baseline, Unset):
            baseline = UNSET
        else:
            baseline = ProjectReleaseConfigVersion.from_dict(_baseline)

        _target = d.pop("target", UNSET)
        target: ProjectReleaseConfigVersion | Unset
        if isinstance(_target, Unset):
            target = UNSET
        else:
            target = ProjectReleaseConfigVersion.from_dict(_target)

        project_release_environment_config_diff = cls(
            coverage=coverage,
            changes=changes,
            baseline=baseline,
            target=target,
        )

        project_release_environment_config_diff.additional_properties = d
        return project_release_environment_config_diff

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
