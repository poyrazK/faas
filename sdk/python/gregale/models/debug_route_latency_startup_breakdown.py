from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.debug_route_latency_cohort import DebugRouteLatencyCohort


T = TypeVar("T", bound="DebugRouteLatencyStartupBreakdown")


@_attrs_define
class DebugRouteLatencyStartupBreakdown:
    """Baseline and current latency grouped by startup type."""

    warm: DebugRouteLatencyCohort
    """The baseline and current measurements for one startup group."""
    cold_start: DebugRouteLatencyCohort
    """The baseline and current measurements for one startup group."""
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
        from ..models.debug_route_latency_cohort import DebugRouteLatencyCohort

        d = dict(src_dict)
        warm = DebugRouteLatencyCohort.from_dict(d.pop("warm"))

        cold_start = DebugRouteLatencyCohort.from_dict(d.pop("cold_start"))

        debug_route_latency_startup_breakdown = cls(
            warm=warm,
            cold_start=cold_start,
        )

        debug_route_latency_startup_breakdown.additional_properties = d
        return debug_route_latency_startup_breakdown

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
