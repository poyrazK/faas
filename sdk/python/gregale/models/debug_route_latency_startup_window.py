from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.debug_route_latency_cohort_window import DebugRouteLatencyCohortWindow


T = TypeVar("T", bound="DebugRouteLatencyStartupWindow")


@_attrs_define
class DebugRouteLatencyStartupWindow:
    """Warm and cold-start latency measurements in one window."""

    warm: DebugRouteLatencyCohortWindow
    """Request count and available p95 for one startup group and window."""
    cold_start: DebugRouteLatencyCohortWindow
    """Request count and available p95 for one startup group and window."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        warm = self.warm.to_dict()

        cold_start = self.cold_start.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "warm": warm,
                "cold_start": cold_start,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.debug_route_latency_cohort_window import DebugRouteLatencyCohortWindow

        d = dict(src_dict)
        warm = DebugRouteLatencyCohortWindow.from_dict(d.pop("warm"))

        cold_start = DebugRouteLatencyCohortWindow.from_dict(d.pop("cold_start"))

        debug_route_latency_startup_window = cls(
            warm=warm,
            cold_start=cold_start,
        )

        debug_route_latency_startup_window.additional_properties = d
        return debug_route_latency_startup_window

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
