from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="InsightFunnelStepTiming")


@_attrs_define
class InsightFunnelStepTiming:
    """Elapsed time from the preceding matched step among units that completed both steps."""

    samples: int
    p50_ms: float
    """Median elapsed time in milliseconds."""
    p90_ms: float
    """Nearest-rank 90th percentile in milliseconds."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        samples = self.samples

        p50_ms = self.p50_ms

        p90_ms = self.p90_ms

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "samples": samples,
                "p50_ms": p50_ms,
                "p90_ms": p90_ms,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        samples = d.pop("samples")

        p50_ms = d.pop("p50_ms")

        p90_ms = d.pop("p90_ms")

        insight_funnel_step_timing = cls(
            samples=samples,
            p50_ms=p50_ms,
            p90_ms=p90_ms,
        )

        insight_funnel_step_timing.additional_properties = d
        return insight_funnel_step_timing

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
