from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.visual_check_page_pictures_item import VisualCheckPagePicturesItem, check_visual_check_page_pictures_item
from ..models.visual_check_page_state import VisualCheckPageState, check_visual_check_page_state
from ..types import UNSET, Unset

T = TypeVar("T", bound="VisualCheckPage")


@_attrs_define
class VisualCheckPage:
    """One page's result in a visual check."""

    path: str
    state: VisualCheckPageState
    pictures: list[VisualCheckPagePicturesItem]
    """The pictures that can be downloaded."""
    note: str | Unset = UNSET
    """What the pictures do not show, such as another status."""
    changed_percent: float | Unset = UNSET
    """Share of the page that differs. Absent when the pictures were not compared."""
    status_before: int | Unset = UNSET
    status_after: int | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        path = self.path

        state: str = self.state

        pictures = []
        for pictures_item_data in self.pictures:
            pictures_item: str = pictures_item_data
            pictures.append(pictures_item)

        note = self.note

        changed_percent = self.changed_percent

        status_before = self.status_before

        status_after = self.status_after

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "path": path,
                "state": state,
                "pictures": pictures,
            }
        )
        if note is not UNSET:
            field_dict["note"] = note
        if changed_percent is not UNSET:
            field_dict["changed_percent"] = changed_percent
        if status_before is not UNSET:
            field_dict["status_before"] = status_before
        if status_after is not UNSET:
            field_dict["status_after"] = status_after

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        path = d.pop("path")

        state = check_visual_check_page_state(d.pop("state"))

        pictures = []
        _pictures = d.pop("pictures")
        for pictures_item_data in _pictures:
            pictures_item = check_visual_check_page_pictures_item(pictures_item_data)

            pictures.append(pictures_item)

        note = d.pop("note", UNSET)

        changed_percent = d.pop("changed_percent", UNSET)

        status_before = d.pop("status_before", UNSET)

        status_after = d.pop("status_after", UNSET)

        visual_check_page = cls(
            path=path,
            state=state,
            pictures=pictures,
            note=note,
            changed_percent=changed_percent,
            status_before=status_before,
            status_after=status_after,
        )

        visual_check_page.additional_properties = d
        return visual_check_page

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
