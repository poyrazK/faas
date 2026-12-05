from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_event_routing_handler_retry_selection import ReleaseEventRoutingHandlerRetrySelection
    from ..models.release_event_routing_retry_batch_item import ReleaseEventRoutingRetryBatchItem
    from ..models.release_event_routing_retry_batch_summary import ReleaseEventRoutingRetryBatchSummary


T = TypeVar("T", bound="ReleaseEventRoutingRetryBatch")


@_attrs_define
class ReleaseEventRoutingRetryBatch:
    """A saved routing retry batch and its item-level results."""

    batch: ReleaseEventRoutingRetryBatchSummary
    """The identity and aggregate progress of a saved routing retry batch."""
    items: list[ReleaseEventRoutingRetryBatchItem]
    can_cancel: bool | Unset = UNSET
    """Present and true when retries remain pending or waiting and the caller has deploy access to both apps."""
    latest_handler_retry: ReleaseEventRoutingHandlerRetrySelection | Unset = UNSET
    """An approved handler retry selection with the status of its items."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        batch = self.batch.to_dict()

        items = []
        for items_item_data in self.items:
            items_item = items_item_data.to_dict()
            items.append(items_item)

        can_cancel = self.can_cancel

        latest_handler_retry: dict[str, Any] | Unset = UNSET
        if not isinstance(self.latest_handler_retry, Unset):
            latest_handler_retry = self.latest_handler_retry.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "batch": batch,
                "items": items,
            }
        )
        if can_cancel is not UNSET:
            field_dict["can_cancel"] = can_cancel
        if latest_handler_retry is not UNSET:
            field_dict["latest_handler_retry"] = latest_handler_retry

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_event_routing_handler_retry_selection import ReleaseEventRoutingHandlerRetrySelection
        from ..models.release_event_routing_retry_batch_item import ReleaseEventRoutingRetryBatchItem
        from ..models.release_event_routing_retry_batch_summary import ReleaseEventRoutingRetryBatchSummary

        d = dict(src_dict)
        batch = ReleaseEventRoutingRetryBatchSummary.from_dict(d.pop("batch"))

        items = []
        _items = d.pop("items")
        for items_item_data in _items:
            items_item = ReleaseEventRoutingRetryBatchItem.from_dict(items_item_data)

            items.append(items_item)

        can_cancel = d.pop("can_cancel", UNSET)

        _latest_handler_retry = d.pop("latest_handler_retry", UNSET)
        latest_handler_retry: ReleaseEventRoutingHandlerRetrySelection | Unset
        if isinstance(_latest_handler_retry, Unset):
            latest_handler_retry = UNSET
        else:
            latest_handler_retry = ReleaseEventRoutingHandlerRetrySelection.from_dict(_latest_handler_retry)

        release_event_routing_retry_batch = cls(
            batch=batch,
            items=items,
            can_cancel=can_cancel,
            latest_handler_retry=latest_handler_retry,
        )

        release_event_routing_retry_batch.additional_properties = d
        return release_event_routing_retry_batch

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
