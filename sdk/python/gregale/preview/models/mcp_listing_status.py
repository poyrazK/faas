from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.mcp_listing_incident import MCPListingIncident
    from ..models.mcp_listing_status_day import MCPListingStatusDay
    from ..models.mcp_listing_status_span import MCPListingStatusSpan


T = TypeVar("T", bound="MCPListingStatus")


@_attrs_define
class MCPListingStatus:
    """The server's record from customers' real calls, when the seller shows it: percentages and latency only, never call
    counts.

    """

    window: MCPListingStatusSpan
    """The last 30 UTC days. Percentages are left out when enough_calls is false (under 20 calls a day)."""
    days: list[MCPListingStatusDay]
    """The last 90 UTC days, oldest first."""
    incident: MCPListingIncident | Unset = UNSET
    """An open readiness incident: its scope and when it started, never its rule or values."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        window = self.window.to_dict()

        days = []
        for days_item_data in self.days:
            days_item = days_item_data.to_dict()
            days.append(days_item)

        incident: dict[str, Any] | Unset = UNSET
        if not isinstance(self.incident, Unset):
            incident = self.incident.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "window": window,
                "days": days,
            }
        )
        if incident is not UNSET:
            field_dict["incident"] = incident

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.mcp_listing_incident import MCPListingIncident
        from ..models.mcp_listing_status_day import MCPListingStatusDay
        from ..models.mcp_listing_status_span import MCPListingStatusSpan

        d = dict(src_dict)
        window = MCPListingStatusSpan.from_dict(d.pop("window"))

        days = []
        _days = d.pop("days")
        for days_item_data in _days:
            days_item = MCPListingStatusDay.from_dict(days_item_data)

            days.append(days_item)

        _incident = d.pop("incident", UNSET)
        incident: MCPListingIncident | Unset
        if isinstance(_incident, Unset):
            incident = UNSET
        else:
            incident = MCPListingIncident.from_dict(_incident)

        mcp_listing_status = cls(
            window=window,
            days=days,
            incident=incident,
        )

        mcp_listing_status.additional_properties = d
        return mcp_listing_status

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
