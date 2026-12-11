from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.project_environment_config_change import ProjectEnvironmentConfigChange


T = TypeVar("T", bound="ProjectEnvironmentConfigVersion")


@_attrs_define
class ProjectEnvironmentConfigVersion:
    """One stored configuration version and the keys it changed from the version before it."""

    version: int
    config_hash: str
    created_at: datetime.datetime
    changes: list[ProjectEnvironmentConfigChange]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        version = self.version

        config_hash = self.config_hash

        created_at = self.created_at.isoformat()

        changes = []
        for changes_item_data in self.changes:
            changes_item = changes_item_data.to_dict()
            changes.append(changes_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "version": version,
                "config_hash": config_hash,
                "created_at": created_at,
                "changes": changes,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_environment_config_change import ProjectEnvironmentConfigChange

        d = dict(src_dict)
        version = d.pop("version")

        config_hash = d.pop("config_hash")

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        changes = []
        _changes = d.pop("changes")
        for changes_item_data in _changes:
            changes_item = ProjectEnvironmentConfigChange.from_dict(changes_item_data)

            changes.append(changes_item)

        project_environment_config_version = cls(
            version=version,
            config_hash=config_hash,
            created_at=created_at,
            changes=changes,
        )

        project_environment_config_version.additional_properties = d
        return project_environment_config_version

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
