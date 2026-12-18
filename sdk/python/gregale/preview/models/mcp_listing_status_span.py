from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="MCPListingStatusSpan")


@_attrs_define
class MCPListingStatusSpan:
    """The last 30 UTC days. Percentages are left out when enough_calls is false (under 20 calls a day)."""

    days: int
    enough_calls: bool
    availability_percent: float | Unset = UNSET
    error_percent: float | Unset = UNSET
    p50_ms: int | Unset = UNSET
    p95_ms: int | Unset = UNSET
    maintenance_hours: int | Unset = UNSET
    """hours in a readiness maintenance window, left out of availability"""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        days = self.days

        enough_calls = self.enough_calls

        availability_percent = self.availability_percent

        error_percent = self.error_percent

        p50_ms = self.p50_ms

        p95_ms = self.p95_ms

        maintenance_hours = self.maintenance_hours

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "days": days,
                "enough_calls": enough_calls,
            }
        )
        if availability_percent is not UNSET:
            field_dict["availability_percent"] = availability_percent
        if error_percent is not UNSET:
            field_dict["error_percent"] = error_percent
        if p50_ms is not UNSET:
            field_dict["p50_ms"] = p50_ms
        if p95_ms is not UNSET:
            field_dict["p95_ms"] = p95_ms
        if maintenance_hours is not UNSET:
            field_dict["maintenance_hours"] = maintenance_hours

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        days = d.pop("days")

        enough_calls = d.pop("enough_calls")

        availability_percent = d.pop("availability_percent", UNSET)

        error_percent = d.pop("error_percent", UNSET)

        p50_ms = d.pop("p50_ms", UNSET)

        p95_ms = d.pop("p95_ms", UNSET)

        maintenance_hours = d.pop("maintenance_hours", UNSET)

        mcp_listing_status_span = cls(
            days=days,
            enough_calls=enough_calls,
            availability_percent=availability_percent,
            error_percent=error_percent,
            p50_ms=p50_ms,
            p95_ms=p95_ms,
            maintenance_hours=maintenance_hours,
        )

        mcp_listing_status_span.additional_properties = d
        return mcp_listing_status_span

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
