from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_diff_activation_item import ReleaseDiffActivationItem
    from ..models.release_diff_activation_side import ReleaseDiffActivationSide


T = TypeVar("T", bound="ReleaseDiffActivationPage")


@_attrs_define
class ReleaseDiffActivationPage:
    """A page of recorded serving events for the deployment being compared."""

    target: ReleaseDiffActivationSide
    """The deployment identifier and revision for one side of a serving event."""
    items: list[ReleaseDiffActivationItem]
    next_after: str | Unset = UNSET
    """Cursor for the next page when more receipts exist."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        target = self.target.to_dict()

        items = []
        for items_item_data in self.items:
            items_item = items_item_data.to_dict()
            items.append(items_item)

        next_after = self.next_after

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "target": target,
                "items": items,
            }
        )
        if next_after is not UNSET:
            field_dict["next_after"] = next_after

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_diff_activation_item import ReleaseDiffActivationItem
        from ..models.release_diff_activation_side import ReleaseDiffActivationSide

        d = dict(src_dict)
        target = ReleaseDiffActivationSide.from_dict(d.pop("target"))

        items = []
        _items = d.pop("items")
        for items_item_data in _items:
            items_item = ReleaseDiffActivationItem.from_dict(items_item_data)

            items.append(items_item)

        next_after = d.pop("next_after", UNSET)

        release_diff_activation_page = cls(
            target=target,
            items=items,
            next_after=next_after,
        )

        release_diff_activation_page.additional_properties = d
        return release_diff_activation_page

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
