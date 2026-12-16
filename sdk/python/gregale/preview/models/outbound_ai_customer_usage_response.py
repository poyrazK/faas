from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.outbound_ai_customer_usage_item import OutboundAICustomerUsageItem


T = TypeVar("T", bound="OutboundAICustomerUsageResponse")


@_attrs_define
class OutboundAICustomerUsageResponse:
    """One UTC day of per-customer AI usage, most expensive first."""

    usage_date: datetime.date
    tracked_customers: int
    """Customers with AI usage on the day."""
    items: list[OutboundAICustomerUsageItem]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        usage_date = self.usage_date.isoformat()

        tracked_customers = self.tracked_customers

        items = []
        for items_item_data in self.items:
            items_item = items_item_data.to_dict()
            items.append(items_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "usage_date": usage_date,
                "tracked_customers": tracked_customers,
                "items": items,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.outbound_ai_customer_usage_item import OutboundAICustomerUsageItem

        d = dict(src_dict)
        usage_date = datetime.date.fromisoformat(d.pop("usage_date"))

        tracked_customers = d.pop("tracked_customers")

        items = []
        _items = d.pop("items")
        for items_item_data in _items:
            items_item = OutboundAICustomerUsageItem.from_dict(items_item_data)

            items.append(items_item)

        outbound_ai_customer_usage_response = cls(
            usage_date=usage_date,
            tracked_customers=tracked_customers,
            items=items,
        )

        outbound_ai_customer_usage_response.additional_properties = d
        return outbound_ai_customer_usage_response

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
