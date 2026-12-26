from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="DebugStatusMemorySize")


@_attrs_define
class DebugStatusMemorySize:
    """Present when the app's guest memory peak over the last 7 days, measured for at least a day at its current size, fits
    a smaller ram_mb with room for twice that peak. Advice only. Shown where Gregale has released memory warnings to the
    account.

    """

    current_mb: int
    """The app's ram_mb today, which the suggestion would lower."""
    suggested_mb: int
    """The smaller ram_mb, in 64 MB steps; never below 256 MB."""
    peak_mb: int
    """The highest app memory measured in the window."""
    window_hours: int
    """How much of the 7-day window was measured at the current size."""
    saving_percent: int
    """How much less a running second bills at suggested_mb (billing charges ram_mb + 8 MB)."""
    advice: str
    """The same suggestion the app health memory_size check gives."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        current_mb = self.current_mb

        suggested_mb = self.suggested_mb

        peak_mb = self.peak_mb

        window_hours = self.window_hours

        saving_percent = self.saving_percent

        advice = self.advice

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "current_mb": current_mb,
                "suggested_mb": suggested_mb,
                "peak_mb": peak_mb,
                "window_hours": window_hours,
                "saving_percent": saving_percent,
                "advice": advice,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        current_mb = d.pop("current_mb")

        suggested_mb = d.pop("suggested_mb")

        peak_mb = d.pop("peak_mb")

        window_hours = d.pop("window_hours")

        saving_percent = d.pop("saving_percent")

        advice = d.pop("advice")

        debug_status_memory_size = cls(
            current_mb=current_mb,
            suggested_mb=suggested_mb,
            peak_mb=peak_mb,
            window_hours=window_hours,
            saving_percent=saving_percent,
            advice=advice,
        )

        debug_status_memory_size.additional_properties = d
        return debug_status_memory_size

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
