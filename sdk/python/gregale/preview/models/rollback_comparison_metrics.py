from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="RollbackComparisonMetrics")


@_attrs_define
class RollbackComparisonMetrics:
    """Request and latency metrics for one deployment in the window."""

    requests: int
    server_errors: int
    latency_requests: int
    http_5xx_rate_pct: float | Unset = UNSET
    """ Percentage in the range 0 to 100. Absent if fewer than 20 requests were observed. """
    p95_latency_ms: float | Unset = UNSET
    """ Estimated p95 in milliseconds. Absent if fewer than 100 eligible latency samples or the percentile is
    unavailable. """
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        requests = self.requests

        server_errors = self.server_errors

        latency_requests = self.latency_requests

        http_5xx_rate_pct = self.http_5xx_rate_pct

        p95_latency_ms = self.p95_latency_ms

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "requests": requests,
                "server_errors": server_errors,
                "latency_requests": latency_requests,
            }
        )
        if http_5xx_rate_pct is not UNSET:
            field_dict["http_5xx_rate_pct"] = http_5xx_rate_pct
        if p95_latency_ms is not UNSET:
            field_dict["p95_latency_ms"] = p95_latency_ms

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        requests = d.pop("requests")

        server_errors = d.pop("server_errors")

        latency_requests = d.pop("latency_requests")

        http_5xx_rate_pct = d.pop("http_5xx_rate_pct", UNSET)

        p95_latency_ms = d.pop("p95_latency_ms", UNSET)

        rollback_comparison_metrics = cls(
            requests=requests,
            server_errors=server_errors,
            latency_requests=latency_requests,
            http_5xx_rate_pct=http_5xx_rate_pct,
            p95_latency_ms=p95_latency_ms,
        )

        rollback_comparison_metrics.additional_properties = d
        return rollback_comparison_metrics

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
