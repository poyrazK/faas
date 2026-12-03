from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.project_release_activation import ProjectReleaseActivation


T = TypeVar("T", bound="ProjectReleaseActivationPage")


@_attrs_define
class ProjectReleaseActivationPage:
    """A newest-first page of committed release activations for an environment."""

    items: list[ProjectReleaseActivation]
    next_before: str | Unset = UNSET
    """Cursor for the next page of older project release activations."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        items = []
        for items_item_data in self.items:
            items_item = items_item_data.to_dict()
            items.append(items_item)

        next_before = self.next_before

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "items": items,
            }
        )
        if next_before is not UNSET:
            field_dict["next_before"] = next_before

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_release_activation import ProjectReleaseActivation

        d = dict(src_dict)
        items = []
        _items = d.pop("items")
        for items_item_data in _items:
            items_item = ProjectReleaseActivation.from_dict(items_item_data)

            items.append(items_item)

        next_before = d.pop("next_before", UNSET)

        project_release_activation_page = cls(
            items=items,
            next_before=next_before,
        )

        project_release_activation_page.additional_properties = d
        return project_release_activation_page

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
