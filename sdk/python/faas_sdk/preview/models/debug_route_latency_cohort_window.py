from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="DebugRouteLatencyCohortWindow")


@_attrs_define
class DebugRouteLatencyCohortWindow:
    """Request count and available p95 for one startup group and window."""

    request_count: int
    p95_ms: int | Unset = UNSET
    """ Count-weighted p95. Present when the group contains at least 100 observed requests in this window. """
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        request_count = self.request_count

        p95_ms = self.p95_ms

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "request_count": request_count,
            }
        )
        if p95_ms is not UNSET:
            field_dict["p95_ms"] = p95_ms

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        request_count = d.pop("request_count")

        p95_ms = d.pop("p95_ms", UNSET)

        debug_route_latency_cohort_window = cls(
            request_count=request_count,
            p95_ms=p95_ms,
        )

        debug_route_latency_cohort_window.additional_properties = d
        return debug_route_latency_cohort_window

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
