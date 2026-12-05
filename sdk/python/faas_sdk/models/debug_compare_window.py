from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="DebugCompareWindow")


@_attrs_define
class DebugCompareWindow:
    """The effective comparison window and any retention or settlement adjustments."""

    start: datetime.datetime
    end: datetime.datetime
    """Exclusive window end."""
    retention_clamped: bool
    """Plan retention shortened the start."""
    settling_clamped: bool | Unset = UNSET
    """The automatic target window ends at the latest settled minute."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        start = self.start.isoformat()

        end = self.end.isoformat()

        retention_clamped = self.retention_clamped

        settling_clamped = self.settling_clamped

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "start": start,
                "end": end,
                "retention_clamped": retention_clamped,
            }
        )
        if settling_clamped is not UNSET:
            field_dict["settling_clamped"] = settling_clamped

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        start = datetime.datetime.fromisoformat(d.pop("start"))

        end = datetime.datetime.fromisoformat(d.pop("end"))

        retention_clamped = d.pop("retention_clamped")

        settling_clamped = d.pop("settling_clamped", UNSET)

        debug_compare_window = cls(
            start=start,
            end=end,
            retention_clamped=retention_clamped,
            settling_clamped=settling_clamped,
        )

        debug_compare_window.additional_properties = d
        return debug_compare_window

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
