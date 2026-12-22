from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="DebugCompareTraceCoverage")


@_attrs_define
class DebugCompareTraceCoverage:
    """Sample counts and truncation status for slow-request trace evidence."""

    retained_slow_requests: int
    """Represented slow requests in the comparison including grouped telemetry."""
    inspected_requests: int
    """Individually retained requests examined for trace coverage."""
    usable_traces: int
    """Distinct matching traces with a complete recorded critical path within the sample."""
    sample_truncated: bool
    """More individually retained requests qualify than the sample limit."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        retained_slow_requests = self.retained_slow_requests

        inspected_requests = self.inspected_requests

        usable_traces = self.usable_traces

        sample_truncated = self.sample_truncated

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "retained_slow_requests": retained_slow_requests,
                "inspected_requests": inspected_requests,
                "usable_traces": usable_traces,
                "sample_truncated": sample_truncated,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        retained_slow_requests = d.pop("retained_slow_requests")

        inspected_requests = d.pop("inspected_requests")

        usable_traces = d.pop("usable_traces")

        sample_truncated = d.pop("sample_truncated")

        debug_compare_trace_coverage = cls(
            retained_slow_requests=retained_slow_requests,
            inspected_requests=inspected_requests,
            usable_traces=usable_traces,
            sample_truncated=sample_truncated,
        )

        debug_compare_trace_coverage.additional_properties = d
        return debug_compare_trace_coverage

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
