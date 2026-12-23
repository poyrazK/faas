from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="MCPListingStatusDay")


@_attrs_define
class MCPListingStatusDay:
    """One UTC day of the status strip."""

    date: datetime.date
    enough_calls: bool
    availability_percent: float | Unset = UNSET
    maintenance_hours: int | Unset = UNSET
    """this day's hours of scheduled maintenance, not counted against availability"""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        date = self.date.isoformat()

        enough_calls = self.enough_calls

        availability_percent = self.availability_percent

        maintenance_hours = self.maintenance_hours

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "date": date,
                "enough_calls": enough_calls,
            }
        )
        if availability_percent is not UNSET:
            field_dict["availability_percent"] = availability_percent
        if maintenance_hours is not UNSET:
            field_dict["maintenance_hours"] = maintenance_hours

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        date = datetime.date.fromisoformat(d.pop("date"))

        enough_calls = d.pop("enough_calls")

        availability_percent = d.pop("availability_percent", UNSET)

        maintenance_hours = d.pop("maintenance_hours", UNSET)

        mcp_listing_status_day = cls(
            date=date,
            enough_calls=enough_calls,
            availability_percent=availability_percent,
            maintenance_hours=maintenance_hours,
        )

        mcp_listing_status_day.additional_properties = d
        return mcp_listing_status_day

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
