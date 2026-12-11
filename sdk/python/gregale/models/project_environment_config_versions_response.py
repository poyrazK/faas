from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.project_environment_config_version import ProjectEnvironmentConfigVersion


T = TypeVar("T", bound="ProjectEnvironmentConfigVersionsResponse")


@_attrs_define
class ProjectEnvironmentConfigVersionsResponse:
    """An environment's configuration versions, newest first."""

    project_slug: str
    environment: str
    versions: list[ProjectEnvironmentConfigVersion]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        project_slug = self.project_slug

        environment = self.environment

        versions = []
        for versions_item_data in self.versions:
            versions_item = versions_item_data.to_dict()
            versions.append(versions_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "project_slug": project_slug,
                "environment": environment,
                "versions": versions,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_environment_config_version import ProjectEnvironmentConfigVersion

        d = dict(src_dict)
        project_slug = d.pop("project_slug")

        environment = d.pop("environment")

        versions = []
        _versions = d.pop("versions")
        for versions_item_data in _versions:
            versions_item = ProjectEnvironmentConfigVersion.from_dict(versions_item_data)

            versions.append(versions_item)

        project_environment_config_versions_response = cls(
            project_slug=project_slug,
            environment=environment,
            versions=versions,
        )

        project_environment_config_versions_response.additional_properties = d
        return project_environment_config_versions_response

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
