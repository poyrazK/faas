from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="VisualCheckSettings")


@_attrs_define
class VisualCheckSettings:
    """Which pages of an app are compared when it is released."""

    app: str
    enabled: bool
    paths: list[str]
    max_difference_percent: float
    """Share of a page that may differ before it counts as changed."""
    hold: bool
    """A changed release waits in its first canary stage until someone accepts it."""
    width: int | Unset = UNSET
    """Browser width in CSS pixels."""
    enabled_at: datetime.datetime | Unset = UNSET
    updated_by: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app = self.app

        enabled = self.enabled

        paths = self.paths

        max_difference_percent = self.max_difference_percent

        hold = self.hold

        width = self.width

        enabled_at: str | Unset = UNSET
        if not isinstance(self.enabled_at, Unset):
            enabled_at = self.enabled_at.isoformat()

        updated_by = self.updated_by

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app": app,
                "enabled": enabled,
                "paths": paths,
                "max_difference_percent": max_difference_percent,
                "hold": hold,
            }
        )
        if width is not UNSET:
            field_dict["width"] = width
        if enabled_at is not UNSET:
            field_dict["enabled_at"] = enabled_at
        if updated_by is not UNSET:
            field_dict["updated_by"] = updated_by

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        app = d.pop("app")

        enabled = d.pop("enabled")

        paths = cast(list[str], d.pop("paths"))

        max_difference_percent = d.pop("max_difference_percent")

        hold = d.pop("hold")

        width = d.pop("width", UNSET)

        _enabled_at = d.pop("enabled_at", UNSET)
        enabled_at: datetime.datetime | Unset
        if isinstance(_enabled_at, Unset):
            enabled_at = UNSET
        else:
            enabled_at = datetime.datetime.fromisoformat(_enabled_at)

        updated_by = d.pop("updated_by", UNSET)

        visual_check_settings = cls(
            app=app,
            enabled=enabled,
            paths=paths,
            max_difference_percent=max_difference_percent,
            hold=hold,
            width=width,
            enabled_at=enabled_at,
            updated_by=updated_by,
        )

        visual_check_settings.additional_properties = d
        return visual_check_settings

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
