from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.release_event_routing_retry_batch_handler_request import ReleaseEventRoutingRetryBatchHandlerRequest


T = TypeVar("T", bound="ReleaseEventRoutingHandlerRetrySelectionRequest")


@_attrs_define
class ReleaseEventRoutingHandlerRetrySelectionRequest:
    """Confirms the batch positions selected for handler replay."""

    idempotency_key: UUID
    """Unique request key scoped to this retry batch and actor."""
    items: list[ReleaseEventRoutingRetryBatchHandlerRequest]
    """Exact handler retry objects from distinct positions in the routing batch."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        idempotency_key = str(self.idempotency_key)

        items = []
        for items_item_data in self.items:
            items_item = items_item_data.to_dict()
            items.append(items_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "idempotency_key": idempotency_key,
                "items": items,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_event_routing_retry_batch_handler_request import (
            ReleaseEventRoutingRetryBatchHandlerRequest,
        )

        d = dict(src_dict)
        idempotency_key = UUID(d.pop("idempotency_key"))

        items = []
        _items = d.pop("items")
        for items_item_data in _items:
            items_item = ReleaseEventRoutingRetryBatchHandlerRequest.from_dict(items_item_data)

            items.append(items_item)

        release_event_routing_handler_retry_selection_request = cls(
            idempotency_key=idempotency_key,
            items=items,
        )

        release_event_routing_handler_retry_selection_request.additional_properties = d
        return release_event_routing_handler_retry_selection_request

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
