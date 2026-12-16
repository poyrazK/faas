from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_diff_activation_side import ReleaseDiffActivationSide


T = TypeVar("T", bound="ProjectReleaseActivationRestoredWorkload")


@_attrs_define
class ProjectReleaseActivationRestoredWorkload:
    """A workload and release restored by a project rollback activation."""

    app_id: UUID
    release: ReleaseDiffActivationSide
    """The deployment identifier and revision for one side of a serving event."""
    app_slug: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app_id = str(self.app_id)

        release = self.release.to_dict()

        app_slug = self.app_slug

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app_id": app_id,
                "release": release,
            }
        )
        if app_slug is not UNSET:
            field_dict["app_slug"] = app_slug

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_diff_activation_side import ReleaseDiffActivationSide

        d = dict(src_dict)
        app_id = UUID(d.pop("app_id"))

        release = ReleaseDiffActivationSide.from_dict(d.pop("release"))

        app_slug = d.pop("app_slug", UNSET)

        project_release_activation_restored_workload = cls(
            app_id=app_id,
            release=release,
            app_slug=app_slug,
        )

        project_release_activation_restored_workload.additional_properties = d
        return project_release_activation_restored_workload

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
