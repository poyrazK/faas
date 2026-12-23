from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="MCPServerStatusWindow")


@_attrs_define
class MCPServerStatusWindow:
    """Calls, errors, availability and latency over one span of time."""

    start: datetime.datetime
    end: datetime.datetime
    calls: int
    counted: int
    """calls minus refusals"""
    app_errors: int
    """5xx the server returned"""
    platform_errors: int
    """calls that failed before the server began to answer"""
    refusals: int
    """calls the gateway refused (auth, limits, spend caps)"""
    enough_calls: bool
    availability_percent: float
    error_percent: float
    p50_ms: int
    p95_ms: int
    latency_max_ms: int
    maintenance_hours: int | Unset = UNSET
    """hours overlapping a readiness maintenance window; their calls are left out of availability only"""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        start = self.start.isoformat()

        end = self.end.isoformat()

        calls = self.calls

        counted = self.counted

        app_errors = self.app_errors

        platform_errors = self.platform_errors

        refusals = self.refusals

        enough_calls = self.enough_calls

        availability_percent = self.availability_percent

        error_percent = self.error_percent

        p50_ms = self.p50_ms

        p95_ms = self.p95_ms

        latency_max_ms = self.latency_max_ms

        maintenance_hours = self.maintenance_hours

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "start": start,
                "end": end,
                "calls": calls,
                "counted": counted,
                "app_errors": app_errors,
                "platform_errors": platform_errors,
                "refusals": refusals,
                "enough_calls": enough_calls,
                "availability_percent": availability_percent,
                "error_percent": error_percent,
                "p50_ms": p50_ms,
                "p95_ms": p95_ms,
                "latency_max_ms": latency_max_ms,
            }
        )
        if maintenance_hours is not UNSET:
            field_dict["maintenance_hours"] = maintenance_hours

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        start = datetime.datetime.fromisoformat(d.pop("start"))

        end = datetime.datetime.fromisoformat(d.pop("end"))

        calls = d.pop("calls")

        counted = d.pop("counted")

        app_errors = d.pop("app_errors")

        platform_errors = d.pop("platform_errors")

        refusals = d.pop("refusals")

        enough_calls = d.pop("enough_calls")

        availability_percent = d.pop("availability_percent")

        error_percent = d.pop("error_percent")

        p50_ms = d.pop("p50_ms")

        p95_ms = d.pop("p95_ms")

        latency_max_ms = d.pop("latency_max_ms")

        maintenance_hours = d.pop("maintenance_hours", UNSET)

        mcp_server_status_window = cls(
            start=start,
            end=end,
            calls=calls,
            counted=counted,
            app_errors=app_errors,
            platform_errors=platform_errors,
            refusals=refusals,
            enough_calls=enough_calls,
            availability_percent=availability_percent,
            error_percent=error_percent,
            p50_ms=p50_ms,
            p95_ms=p95_ms,
            latency_max_ms=latency_max_ms,
            maintenance_hours=maintenance_hours,
        )

        mcp_server_status_window.additional_properties = d
        return mcp_server_status_window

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
