from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define

if TYPE_CHECKING:
    from ..models.release_event_routing_recovery_retry_request import ReleaseEventRoutingRecoveryRetryRequest


T = TypeVar("T", bound="ReleaseEventRoutingRetryBatchRequest")


@_attrs_define
class ReleaseEventRoutingRetryBatchRequest:
    """Confirms the incident recovery items to retry in a saved routing batch."""

    idempotency_key: UUID
    """Reuse this key with the same items in the same order to recover the same batch. Scoped to the confirming
    actor and incident."""
    items: list[ReleaseEventRoutingRecoveryRetryRequest]
    """Distinct attempts with exact acceptance timestamps at microsecond precision. Batches always wait when
    capacity is full."""

    def to_dict(self) -> dict[str, Any]:
        idempotency_key = str(self.idempotency_key)

        items = []
        for items_item_data in self.items:
            items_item = items_item_data.to_dict()
            items.append(items_item)

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "idempotency_key": idempotency_key,
                "items": items,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_event_routing_recovery_retry_request import ReleaseEventRoutingRecoveryRetryRequest

        d = dict(src_dict)
        idempotency_key = UUID(d.pop("idempotency_key"))

        items = []
        _items = d.pop("items")
        for items_item_data in _items:
            items_item = ReleaseEventRoutingRecoveryRetryRequest.from_dict(items_item_data)

            items.append(items_item)

        release_event_routing_retry_batch_request = cls(
            idempotency_key=idempotency_key,
            items=items,
        )

        return release_event_routing_retry_batch_request
