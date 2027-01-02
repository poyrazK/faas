from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.api_caller import APICaller


T = TypeVar("T", bound="APIRouteCallers")


@_attrs_define
class APIRouteCallers:
    """Who called a changed route in the retained request telemetry."""

    requests: int
    anonymous_requests: int
    """Requests without a customer's key."""
    customers: list[APICaller]
    last_called_at: datetime.datetime | Unset = UNSET
    truncated: bool | Unset = UNSET
    """More customers called than are listed."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        requests = self.requests

        anonymous_requests = self.anonymous_requests

        customers = []
        for customers_item_data in self.customers:
            customers_item = customers_item_data.to_dict()
            customers.append(customers_item)

        last_called_at: str | Unset = UNSET
        if not isinstance(self.last_called_at, Unset):
            last_called_at = self.last_called_at.isoformat()

        truncated = self.truncated

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "requests": requests,
                "anonymous_requests": anonymous_requests,
                "customers": customers,
            }
        )
        if last_called_at is not UNSET:
            field_dict["last_called_at"] = last_called_at
        if truncated is not UNSET:
            field_dict["truncated"] = truncated

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.api_caller import APICaller

        d = dict(src_dict)
        requests = d.pop("requests")

        anonymous_requests = d.pop("anonymous_requests")

        customers = []
        _customers = d.pop("customers")
        for customers_item_data in _customers:
            customers_item = APICaller.from_dict(customers_item_data)

            customers.append(customers_item)

        _last_called_at = d.pop("last_called_at", UNSET)
        last_called_at: datetime.datetime | Unset
        if isinstance(_last_called_at, Unset):
            last_called_at = UNSET
        else:
            last_called_at = datetime.datetime.fromisoformat(_last_called_at)

        truncated = d.pop("truncated", UNSET)

        api_route_callers = cls(
            requests=requests,
            anonymous_requests=anonymous_requests,
            customers=customers,
            last_called_at=last_called_at,
            truncated=truncated,
        )

        api_route_callers.additional_properties = d
        return api_route_callers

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
