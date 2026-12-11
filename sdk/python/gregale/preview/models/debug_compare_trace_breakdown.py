from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.debug_compare_trace_coverage import DebugCompareTraceCoverage
    from ..models.debug_compare_trace_pattern import DebugCompareTracePattern


T = TypeVar("T", bound="DebugCompareTraceBreakdown")


@_attrs_define
class DebugCompareTraceBreakdown:
    """Observed patterns in a recent bounded sample of individually retained slow requests on each release."""

    route: str
    slow_request_threshold_ms: int
    sample_limit: int
    """Max newest individual requests inspected per side."""
    baseline: DebugCompareTraceCoverage
    """Sample counts and truncation status for slow-request trace evidence."""
    target: DebugCompareTraceCoverage
    """Sample counts and truncation status for slow-request trace evidence."""
    patterns: list[DebugCompareTracePattern]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        route = self.route

        slow_request_threshold_ms = self.slow_request_threshold_ms

        sample_limit = self.sample_limit

        baseline = self.baseline.to_dict()

        target = self.target.to_dict()

        patterns = []
        for patterns_item_data in self.patterns:
            patterns_item = patterns_item_data.to_dict()
            patterns.append(patterns_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "route": route,
                "slow_request_threshold_ms": slow_request_threshold_ms,
                "sample_limit": sample_limit,
                "baseline": baseline,
                "target": target,
                "patterns": patterns,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.debug_compare_trace_coverage import DebugCompareTraceCoverage
        from ..models.debug_compare_trace_pattern import DebugCompareTracePattern

        d = dict(src_dict)
        route = d.pop("route")

        slow_request_threshold_ms = d.pop("slow_request_threshold_ms")

        sample_limit = d.pop("sample_limit")

        baseline = DebugCompareTraceCoverage.from_dict(d.pop("baseline"))

        target = DebugCompareTraceCoverage.from_dict(d.pop("target"))

        patterns = []
        _patterns = d.pop("patterns")
        for patterns_item_data in _patterns:
            patterns_item = DebugCompareTracePattern.from_dict(patterns_item_data)

            patterns.append(patterns_item)

        debug_compare_trace_breakdown = cls(
            route=route,
            slow_request_threshold_ms=slow_request_threshold_ms,
            sample_limit=sample_limit,
            baseline=baseline,
            target=target,
            patterns=patterns,
        )

        debug_compare_trace_breakdown.additional_properties = d
        return debug_compare_trace_breakdown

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
