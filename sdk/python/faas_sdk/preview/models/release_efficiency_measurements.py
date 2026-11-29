from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="ReleaseEfficiencyMeasurements")


@_attrs_define
class ReleaseEfficiencyMeasurements:
    """Compute and request measurements for one window."""

    compute_gb_seconds_per_1000_successes: float
    """Metered MB-seconds divided by 1024 and normalized to 1,000 successes."""
    p95_ms: int
    server_error_rate_percent: float
    wakes_per_1000_requests: float | Unset = UNSET
    """Distinct request-triggered cold boots and snapshot restores per 1,000 requests. Omitted if request execution
    labels are incomplete."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        compute_gb_seconds_per_1000_successes = self.compute_gb_seconds_per_1000_successes

        p95_ms = self.p95_ms

        server_error_rate_percent = self.server_error_rate_percent

        wakes_per_1000_requests = self.wakes_per_1000_requests

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "compute_gb_seconds_per_1000_successes": compute_gb_seconds_per_1000_successes,
                "p95_ms": p95_ms,
                "server_error_rate_percent": server_error_rate_percent,
            }
        )
        if wakes_per_1000_requests is not UNSET:
            field_dict["wakes_per_1000_requests"] = wakes_per_1000_requests

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        compute_gb_seconds_per_1000_successes = d.pop("compute_gb_seconds_per_1000_successes")

        p95_ms = d.pop("p95_ms")

        server_error_rate_percent = d.pop("server_error_rate_percent")

        wakes_per_1000_requests = d.pop("wakes_per_1000_requests", UNSET)

        release_efficiency_measurements = cls(
            compute_gb_seconds_per_1000_successes=compute_gb_seconds_per_1000_successes,
            p95_ms=p95_ms,
            server_error_rate_percent=server_error_rate_percent,
            wakes_per_1000_requests=wakes_per_1000_requests,
        )

        release_efficiency_measurements.additional_properties = d
        return release_efficiency_measurements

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
