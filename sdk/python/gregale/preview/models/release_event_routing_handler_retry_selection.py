from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_event_routing_handler_retry_selection_item import ReleaseEventRoutingHandlerRetrySelectionItem
    from ..models.release_event_routing_handler_retry_selection_outcome_counts import (
        ReleaseEventRoutingHandlerRetrySelectionOutcomeCounts,
    )
    from ..models.release_event_routing_retry_batch_cancellation import ReleaseEventRoutingRetryBatchCancellation


T = TypeVar("T", bound="ReleaseEventRoutingHandlerRetrySelection")


@_attrs_define
class ReleaseEventRoutingHandlerRetrySelection:
    """An approved handler retry selection with the status of its items."""

    selection_id: UUID
    created_at: datetime.datetime
    items: list[ReleaseEventRoutingHandlerRetrySelectionItem]
    parent_selection_id: UUID | Unset = UNSET
    """Source selection for a follow-up retry."""
    target_deployment_id: UUID | Unset = UNSET
    """Subscriber deployment reviewed for a follow-up retry."""
    receipt_protection_until: datetime.datetime | Unset = UNSET
    """Deadline for holds acquired at follow-up confirmation. Each hold ends earlier if its item leaves the queue."""
    counts: ReleaseEventRoutingHandlerRetrySelectionOutcomeCounts | Unset = UNSET
    """Mutually exclusive final outcomes for every item in the selection."""
    can_cancel: bool | Unset = UNSET
    """Present and true when items remain pending or waiting and the caller has deploy access to both apps."""
    cancellation: ReleaseEventRoutingRetryBatchCancellation | Unset = UNSET
    """The result of a request to stop pending work in a routing retry batch."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        selection_id = str(self.selection_id)

        created_at = self.created_at.isoformat()

        items = []
        for items_item_data in self.items:
            items_item = items_item_data.to_dict()
            items.append(items_item)

        parent_selection_id: str | Unset = UNSET
        if not isinstance(self.parent_selection_id, Unset):
            parent_selection_id = str(self.parent_selection_id)

        target_deployment_id: str | Unset = UNSET
        if not isinstance(self.target_deployment_id, Unset):
            target_deployment_id = str(self.target_deployment_id)

        receipt_protection_until: str | Unset = UNSET
        if not isinstance(self.receipt_protection_until, Unset):
            receipt_protection_until = self.receipt_protection_until.isoformat()

        counts: dict[str, Any] | Unset = UNSET
        if not isinstance(self.counts, Unset):
            counts = self.counts.to_dict()

        can_cancel = self.can_cancel

        cancellation: dict[str, Any] | Unset = UNSET
        if not isinstance(self.cancellation, Unset):
            cancellation = self.cancellation.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "selection_id": selection_id,
                "created_at": created_at,
                "items": items,
            }
        )
        if parent_selection_id is not UNSET:
            field_dict["parent_selection_id"] = parent_selection_id
        if target_deployment_id is not UNSET:
            field_dict["target_deployment_id"] = target_deployment_id
        if receipt_protection_until is not UNSET:
            field_dict["receipt_protection_until"] = receipt_protection_until
        if counts is not UNSET:
            field_dict["counts"] = counts
        if can_cancel is not UNSET:
            field_dict["can_cancel"] = can_cancel
        if cancellation is not UNSET:
            field_dict["cancellation"] = cancellation

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_event_routing_handler_retry_selection_item import (
            ReleaseEventRoutingHandlerRetrySelectionItem,
        )
        from ..models.release_event_routing_handler_retry_selection_outcome_counts import (
            ReleaseEventRoutingHandlerRetrySelectionOutcomeCounts,
        )
        from ..models.release_event_routing_retry_batch_cancellation import ReleaseEventRoutingRetryBatchCancellation

        d = dict(src_dict)
        selection_id = UUID(d.pop("selection_id"))

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        items = []
        _items = d.pop("items")
        for items_item_data in _items:
            items_item = ReleaseEventRoutingHandlerRetrySelectionItem.from_dict(items_item_data)

            items.append(items_item)

        _parent_selection_id = d.pop("parent_selection_id", UNSET)
        parent_selection_id: UUID | Unset
        if isinstance(_parent_selection_id, Unset):
            parent_selection_id = UNSET
        else:
            parent_selection_id = UUID(_parent_selection_id)

        _target_deployment_id = d.pop("target_deployment_id", UNSET)
        target_deployment_id: UUID | Unset
        if isinstance(_target_deployment_id, Unset):
            target_deployment_id = UNSET
        else:
            target_deployment_id = UUID(_target_deployment_id)

        _receipt_protection_until = d.pop("receipt_protection_until", UNSET)
        receipt_protection_until: datetime.datetime | Unset
        if isinstance(_receipt_protection_until, Unset):
            receipt_protection_until = UNSET
        else:
            receipt_protection_until = datetime.datetime.fromisoformat(_receipt_protection_until)

        _counts = d.pop("counts", UNSET)
        counts: ReleaseEventRoutingHandlerRetrySelectionOutcomeCounts | Unset
        if isinstance(_counts, Unset):
            counts = UNSET
        else:
            counts = ReleaseEventRoutingHandlerRetrySelectionOutcomeCounts.from_dict(_counts)

        can_cancel = d.pop("can_cancel", UNSET)

        _cancellation = d.pop("cancellation", UNSET)
        cancellation: ReleaseEventRoutingRetryBatchCancellation | Unset
        if isinstance(_cancellation, Unset):
            cancellation = UNSET
        else:
            cancellation = ReleaseEventRoutingRetryBatchCancellation.from_dict(_cancellation)

        release_event_routing_handler_retry_selection = cls(
            selection_id=selection_id,
            created_at=created_at,
            items=items,
            parent_selection_id=parent_selection_id,
            target_deployment_id=target_deployment_id,
            receipt_protection_until=receipt_protection_until,
            counts=counts,
            can_cancel=can_cancel,
            cancellation=cancellation,
        )

        release_event_routing_handler_retry_selection.additional_properties = d
        return release_event_routing_handler_retry_selection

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
