from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="DebugRouteLatencyWindow")


@_attrs_define
class DebugRouteLatencyWindow:
    """Count-weighted latency for a route on one release and window."""

    window_start: datetime.datetime
    window_end: datetime.datetime
    deployment_id: UUID
    request_count: int
    p95_ms: int
    """ Weighted p95 in milliseconds. A zero request count indicates an empty window. """
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        window_start = self.window_start.isoformat()

        window_end = self.window_end.isoformat()

        deployment_id = str(self.deployment_id)

        request_count = self.request_count

        p95_ms = self.p95_ms

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "window_start": window_start,
                "window_end": window_end,
                "deployment_id": deployment_id,
                "request_count": request_count,
                "p95_ms": p95_ms,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        window_start = datetime.datetime.fromisoformat(d.pop("window_start"))

        window_end = datetime.datetime.fromisoformat(d.pop("window_end"))

        deployment_id = UUID(d.pop("deployment_id"))

        request_count = d.pop("request_count")

        p95_ms = d.pop("p95_ms")

        debug_route_latency_window = cls(
            window_start=window_start,
            window_end=window_end,
            deployment_id=deployment_id,
            request_count=request_count,
            p95_ms=p95_ms,
        )

        debug_route_latency_window.additional_properties = d
        return debug_route_latency_window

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
