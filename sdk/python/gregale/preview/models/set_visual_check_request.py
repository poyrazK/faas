from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="SetVisualCheckRequest")


@_attrs_define
class SetVisualCheckRequest:
    """The pages to compare and what to do when they changed."""

    paths: list[str]
    """Paths of the app, such as / or /pricing."""
    width: int | Unset = 1280
    max_difference_percent: float | Unset = 0.02
    hold: bool | Unset = False
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        paths = self.paths

        width = self.width

        max_difference_percent = self.max_difference_percent

        hold = self.hold

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "paths": paths,
            }
        )
        if width is not UNSET:
            field_dict["width"] = width
        if max_difference_percent is not UNSET:
            field_dict["max_difference_percent"] = max_difference_percent
        if hold is not UNSET:
            field_dict["hold"] = hold

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        paths = cast(list[str], d.pop("paths"))

        width = d.pop("width", UNSET)

        max_difference_percent = d.pop("max_difference_percent", UNSET)

        hold = d.pop("hold", UNSET)

        set_visual_check_request = cls(
            paths=paths,
            width=width,
            max_difference_percent=max_difference_percent,
            hold=hold,
        )

        set_visual_check_request.additional_properties = d
        return set_visual_check_request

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
