from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_release_activation_change_change import (
    ProjectReleaseActivationChangeChange,
    check_project_release_activation_change_change,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_diff_activation_side import ReleaseDiffActivationSide


T = TypeVar("T", bound="ProjectReleaseActivationChange")


@_attrs_define
class ProjectReleaseActivationChange:
    """An added, removed, or replaced workload release and the availability of its exact diff."""

    app_id: UUID
    change: ProjectReleaseActivationChangeChange
    diff_available: bool
    """The workload's target still has a deployment diff at this activation ID."""
    app_slug: str | Unset = UNSET
    from_: ReleaseDiffActivationSide | Unset = UNSET
    """The deployment identifier and revision for one side of a serving event."""
    to: ReleaseDiffActivationSide | Unset = UNSET
    """The deployment identifier and revision for one side of a serving event."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app_id = str(self.app_id)

        change: str = self.change

        diff_available = self.diff_available

        app_slug = self.app_slug

        from_: dict[str, Any] | Unset = UNSET
        if not isinstance(self.from_, Unset):
            from_ = self.from_.to_dict()

        to: dict[str, Any] | Unset = UNSET
        if not isinstance(self.to, Unset):
            to = self.to.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app_id": app_id,
                "change": change,
                "diff_available": diff_available,
            }
        )
        if app_slug is not UNSET:
            field_dict["app_slug"] = app_slug
        if from_ is not UNSET:
            field_dict["from"] = from_
        if to is not UNSET:
            field_dict["to"] = to

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_diff_activation_side import ReleaseDiffActivationSide

        d = dict(src_dict)
        app_id = UUID(d.pop("app_id"))

        change = check_project_release_activation_change_change(d.pop("change"))

        diff_available = d.pop("diff_available")

        app_slug = d.pop("app_slug", UNSET)

        _from_ = d.pop("from", UNSET)
        from_: ReleaseDiffActivationSide | Unset
        if isinstance(_from_, Unset):
            from_ = UNSET
        else:
            from_ = ReleaseDiffActivationSide.from_dict(_from_)

        _to = d.pop("to", UNSET)
        to: ReleaseDiffActivationSide | Unset
        if isinstance(_to, Unset):
            to = UNSET
        else:
            to = ReleaseDiffActivationSide.from_dict(_to)

        project_release_activation_change = cls(
            app_id=app_id,
            change=change,
            diff_available=diff_available,
            app_slug=app_slug,
            from_=from_,
            to=to,
        )

        project_release_activation_change.additional_properties = d
        return project_release_activation_change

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
