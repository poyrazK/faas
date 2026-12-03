from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.debug_route_latency_finding_baseline_basis import (
    DebugRouteLatencyFindingBaselineBasis,
    check_debug_route_latency_finding_baseline_basis,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.debug_route_latency_sample import DebugRouteLatencySample
    from ..models.debug_route_latency_startup_breakdown import DebugRouteLatencyStartupBreakdown
    from ..models.debug_route_latency_window import DebugRouteLatencyWindow
    from ..models.debug_route_selector import DebugRouteSelector


T = TypeVar("T", bound="DebugRouteLatencyFinding")


@_attrs_define
class DebugRouteLatencyFinding:
    """The baseline and current latency observations for one route."""

    route: DebugRouteSelector
    """An HTTP method and exact normalized telemetry path."""
    baseline_basis: DebugRouteLatencyFindingBaselineBasis
    baseline: DebugRouteLatencyWindow
    """Count-weighted latency for a route on one release and window."""
    current: DebugRouteLatencyWindow
    """Count-weighted latency for a route on one release and window."""
    sample: DebugRouteLatencySample | Unset = UNSET
    """One retained request with its deployment and measured latency."""
    faster_sample: DebugRouteLatencySample | Unset = UNSET
    """One retained request with its deployment and measured latency."""
    baseline_sample: DebugRouteLatencySample | Unset = UNSET
    """One retained request with its deployment and measured latency."""
    cold_start_sample: DebugRouteLatencySample | Unset = UNSET
    """One retained request with its deployment and measured latency."""
    startup_breakdown: DebugRouteLatencyStartupBreakdown | Unset = UNSET
    """Baseline and current latency grouped by startup type."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        route = self.route.to_dict()

        baseline_basis: str = self.baseline_basis

        baseline = self.baseline.to_dict()

        current = self.current.to_dict()

        sample: dict[str, Any] | Unset = UNSET
        if not isinstance(self.sample, Unset):
            sample = self.sample.to_dict()

        faster_sample: dict[str, Any] | Unset = UNSET
        if not isinstance(self.faster_sample, Unset):
            faster_sample = self.faster_sample.to_dict()

        baseline_sample: dict[str, Any] | Unset = UNSET
        if not isinstance(self.baseline_sample, Unset):
            baseline_sample = self.baseline_sample.to_dict()

        cold_start_sample: dict[str, Any] | Unset = UNSET
        if not isinstance(self.cold_start_sample, Unset):
            cold_start_sample = self.cold_start_sample.to_dict()

        startup_breakdown: dict[str, Any] | Unset = UNSET
        if not isinstance(self.startup_breakdown, Unset):
            startup_breakdown = self.startup_breakdown.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "route": route,
                "baseline_basis": baseline_basis,
                "baseline": baseline,
                "current": current,
            }
        )
        if sample is not UNSET:
            field_dict["sample"] = sample
        if faster_sample is not UNSET:
            field_dict["faster_sample"] = faster_sample
        if baseline_sample is not UNSET:
            field_dict["baseline_sample"] = baseline_sample
        if cold_start_sample is not UNSET:
            field_dict["cold_start_sample"] = cold_start_sample
        if startup_breakdown is not UNSET:
            field_dict["startup_breakdown"] = startup_breakdown

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.debug_route_latency_sample import DebugRouteLatencySample
        from ..models.debug_route_latency_startup_breakdown import DebugRouteLatencyStartupBreakdown
        from ..models.debug_route_latency_window import DebugRouteLatencyWindow
        from ..models.debug_route_selector import DebugRouteSelector

        d = dict(src_dict)
        route = DebugRouteSelector.from_dict(d.pop("route"))

        baseline_basis = check_debug_route_latency_finding_baseline_basis(d.pop("baseline_basis"))

        baseline = DebugRouteLatencyWindow.from_dict(d.pop("baseline"))

        current = DebugRouteLatencyWindow.from_dict(d.pop("current"))

        _sample = d.pop("sample", UNSET)
        sample: DebugRouteLatencySample | Unset
        if isinstance(_sample, Unset):
            sample = UNSET
        else:
            sample = DebugRouteLatencySample.from_dict(_sample)

        _faster_sample = d.pop("faster_sample", UNSET)
        faster_sample: DebugRouteLatencySample | Unset
        if isinstance(_faster_sample, Unset):
            faster_sample = UNSET
        else:
            faster_sample = DebugRouteLatencySample.from_dict(_faster_sample)

        _baseline_sample = d.pop("baseline_sample", UNSET)
        baseline_sample: DebugRouteLatencySample | Unset
        if isinstance(_baseline_sample, Unset):
            baseline_sample = UNSET
        else:
            baseline_sample = DebugRouteLatencySample.from_dict(_baseline_sample)

        _cold_start_sample = d.pop("cold_start_sample", UNSET)
        cold_start_sample: DebugRouteLatencySample | Unset
        if isinstance(_cold_start_sample, Unset):
            cold_start_sample = UNSET
        else:
            cold_start_sample = DebugRouteLatencySample.from_dict(_cold_start_sample)

        _startup_breakdown = d.pop("startup_breakdown", UNSET)
        startup_breakdown: DebugRouteLatencyStartupBreakdown | Unset
        if isinstance(_startup_breakdown, Unset):
            startup_breakdown = UNSET
        else:
            startup_breakdown = DebugRouteLatencyStartupBreakdown.from_dict(_startup_breakdown)

        debug_route_latency_finding = cls(
            route=route,
            baseline_basis=baseline_basis,
            baseline=baseline,
            current=current,
            sample=sample,
            faster_sample=faster_sample,
            baseline_sample=baseline_sample,
            cold_start_sample=cold_start_sample,
            startup_breakdown=startup_breakdown,
        )

        debug_route_latency_finding.additional_properties = d
        return debug_route_latency_finding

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
