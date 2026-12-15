from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_release_environment_config_change_kind import (
    ProjectReleaseEnvironmentConfigChangeKind,
    check_project_release_environment_config_change_kind,
)

T = TypeVar("T", bound="ProjectReleaseEnvironmentConfigChange")


@_attrs_define
class ProjectReleaseEnvironmentConfigChange:
    """A key-level change between two published environment configurations."""

    key: str
    """Plain environment variable name."""
    kind: ProjectReleaseEnvironmentConfigChangeKind
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        key = self.key

        kind: str = self.kind

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "key": key,
                "kind": kind,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        key = d.pop("key")

        kind = check_project_release_environment_config_change_kind(d.pop("kind"))

        project_release_environment_config_change = cls(
            key=key,
            kind=kind,
        )

        project_release_environment_config_change.additional_properties = d
        return project_release_environment_config_change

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
