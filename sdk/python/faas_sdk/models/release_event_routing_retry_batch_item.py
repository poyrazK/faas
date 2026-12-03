from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_event_routing_retry_batch_item_reason import (
    ReleaseEventRoutingRetryBatchItemReason,
    check_release_event_routing_retry_batch_item_reason,
)
from ..models.release_event_routing_retry_batch_item_state import (
    ReleaseEventRoutingRetryBatchItemState,
    check_release_event_routing_retry_batch_item_state,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_event_routing_retry_batch_delivery import ReleaseEventRoutingRetryBatchDelivery


T = TypeVar("T", bound="ReleaseEventRoutingRetryBatchItem")


@_attrs_define
class ReleaseEventRoutingRetryBatchItem:
    """One position in a routing retry batch with its original event and observed outcomes."""

    job_id: UUID
    acceptance_id: str
    generation: str
    accepted_at: datetime.datetime
    state: ReleaseEventRoutingRetryBatchItemState
    event_source: str | Unset = UNSET
    """Present when the submitted acceptance matched a retained item of this incident."""
    event_id: str | Unset = UNSET
    item_url: str | Unset = UNSET
    reason: ReleaseEventRoutingRetryBatchItemReason | Unset = UNSET
    cancelled_by_operator: bool | Unset = UNSET
    """True when operator cancellation stopped this retry."""
    delivery: ReleaseEventRoutingRetryBatchDelivery | Unset = UNSET
    """Routing and subscriber outcome for the exact attempt queued by this batch. Present for queued retries."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        job_id = str(self.job_id)

        acceptance_id = self.acceptance_id

        generation = self.generation

        accepted_at = self.accepted_at.isoformat()

        state: str = self.state

        event_source = self.event_source

        event_id = self.event_id

        item_url = self.item_url

        reason: str | Unset = UNSET
        if not isinstance(self.reason, Unset):
            reason = self.reason

        cancelled_by_operator = self.cancelled_by_operator

        delivery: dict[str, Any] | Unset = UNSET
        if not isinstance(self.delivery, Unset):
            delivery = self.delivery.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "job_id": job_id,
                "acceptance_id": acceptance_id,
                "generation": generation,
                "accepted_at": accepted_at,
                "state": state,
            }
        )
        if event_source is not UNSET:
            field_dict["event_source"] = event_source
        if event_id is not UNSET:
            field_dict["event_id"] = event_id
        if item_url is not UNSET:
            field_dict["item_url"] = item_url
        if reason is not UNSET:
            field_dict["reason"] = reason
        if cancelled_by_operator is not UNSET:
            field_dict["cancelled_by_operator"] = cancelled_by_operator
        if delivery is not UNSET:
            field_dict["delivery"] = delivery

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_event_routing_retry_batch_delivery import ReleaseEventRoutingRetryBatchDelivery

        d = dict(src_dict)
        job_id = UUID(d.pop("job_id"))

        acceptance_id = d.pop("acceptance_id")

        generation = d.pop("generation")

        accepted_at = datetime.datetime.fromisoformat(d.pop("accepted_at"))

        state = check_release_event_routing_retry_batch_item_state(d.pop("state"))

        event_source = d.pop("event_source", UNSET)

        event_id = d.pop("event_id", UNSET)

        item_url = d.pop("item_url", UNSET)

        _reason = d.pop("reason", UNSET)
        reason: ReleaseEventRoutingRetryBatchItemReason | Unset
        if isinstance(_reason, Unset):
            reason = UNSET
        else:
            reason = check_release_event_routing_retry_batch_item_reason(_reason)

        cancelled_by_operator = d.pop("cancelled_by_operator", UNSET)

        _delivery = d.pop("delivery", UNSET)
        delivery: ReleaseEventRoutingRetryBatchDelivery | Unset
        if isinstance(_delivery, Unset):
            delivery = UNSET
        else:
            delivery = ReleaseEventRoutingRetryBatchDelivery.from_dict(_delivery)

        release_event_routing_retry_batch_item = cls(
            job_id=job_id,
            acceptance_id=acceptance_id,
            generation=generation,
            accepted_at=accepted_at,
            state=state,
            event_source=event_source,
            event_id=event_id,
            item_url=item_url,
            reason=reason,
            cancelled_by_operator=cancelled_by_operator,
            delivery=delivery,
        )

        release_event_routing_retry_batch_item.additional_properties = d
        return release_event_routing_retry_batch_item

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
