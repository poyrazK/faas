from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.project_release_config_adoption_version import ProjectReleaseConfigAdoptionVersion


T = TypeVar("T", bound="ProjectReleaseConfigAdoptionWorkload")


@_attrs_define
class ProjectReleaseConfigAdoptionWorkload:
    """Running instance counts grouped by their observed configuration versions for one deployment."""

    app_id: UUID
    app_slug: str
    deployment_id: UUID
    running: int
    unknown: int
    """Running instances without evidence for their current wake and environment."""
    versions: list[ProjectReleaseConfigAdoptionVersion]
    current: int | Unset = UNSET
    """Running instances confirmed on the latest published version."""
    behind: int | Unset = UNSET
    """Running instances confirmed on an older published version."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app_id = str(self.app_id)

        app_slug = self.app_slug

        deployment_id = str(self.deployment_id)

        running = self.running

        unknown = self.unknown

        versions = []
        for versions_item_data in self.versions:
            versions_item = versions_item_data.to_dict()
            versions.append(versions_item)

        current = self.current

        behind = self.behind

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app_id": app_id,
                "app_slug": app_slug,
                "deployment_id": deployment_id,
                "running": running,
                "unknown": unknown,
                "versions": versions,
            }
        )
        if current is not UNSET:
            field_dict["current"] = current
        if behind is not UNSET:
            field_dict["behind"] = behind

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_release_config_adoption_version import ProjectReleaseConfigAdoptionVersion

        d = dict(src_dict)
        app_id = UUID(d.pop("app_id"))

        app_slug = d.pop("app_slug")

        deployment_id = UUID(d.pop("deployment_id"))

        running = d.pop("running")

        unknown = d.pop("unknown")

        versions = []
        _versions = d.pop("versions")
        for versions_item_data in _versions:
            versions_item = ProjectReleaseConfigAdoptionVersion.from_dict(versions_item_data)

            versions.append(versions_item)

        current = d.pop("current", UNSET)

        behind = d.pop("behind", UNSET)

        project_release_config_adoption_workload = cls(
            app_id=app_id,
            app_slug=app_slug,
            deployment_id=deployment_id,
            running=running,
            unknown=unknown,
            versions=versions,
            current=current,
            behind=behind,
        )

        project_release_config_adoption_workload.additional_properties = d
        return project_release_config_adoption_workload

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
