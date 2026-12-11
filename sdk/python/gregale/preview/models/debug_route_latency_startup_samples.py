from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.debug_route_latency_sample import DebugRouteLatencySample


T = TypeVar("T", bound="DebugRouteLatencyStartupSamples")


@_attrs_define
class DebugRouteLatencyStartupSamples:
    """Individual retained requests at or above their startup group's p95 in the observed window. An empty object means no
    eligible individual requests were retained.

    """

    warm: DebugRouteLatencySample | Unset = UNSET
    """One retained request with its deployment and measured latency."""
    cold_start: DebugRouteLatencySample | Unset = UNSET
    """One retained request with its deployment and measured latency."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        warm: dict[str, Any] | Unset = UNSET
        if not isinstance(self.warm, Unset):
            warm = self.warm.to_dict()

        cold_start: dict[str, Any] | Unset = UNSET
        if not isinstance(self.cold_start, Unset):
            cold_start = self.cold_start.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update({})
        if warm is not UNSET:
            field_dict["warm"] = warm
        if cold_start is not UNSET:
            field_dict["cold_start"] = cold_start

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.debug_route_latency_sample import DebugRouteLatencySample

        d = dict(src_dict)
        _warm = d.pop("warm", UNSET)
        warm: DebugRouteLatencySample | Unset
        if isinstance(_warm, Unset):
            warm = UNSET
        else:
            warm = DebugRouteLatencySample.from_dict(_warm)

        _cold_start = d.pop("cold_start", UNSET)
        cold_start: DebugRouteLatencySample | Unset
        if isinstance(_cold_start, Unset):
            cold_start = UNSET
        else:
            cold_start = DebugRouteLatencySample.from_dict(_cold_start)

        debug_route_latency_startup_samples = cls(
            warm=warm,
            cold_start=cold_start,
        )

        debug_route_latency_startup_samples.additional_properties = d
        return debug_route_latency_startup_samples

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
