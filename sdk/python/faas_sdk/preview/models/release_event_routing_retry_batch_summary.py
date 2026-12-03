from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_event_routing_retry_batch_cancellation import ReleaseEventRoutingRetryBatchCancellation


T = TypeVar("T", bound="ReleaseEventRoutingRetryBatchSummary")


@_attrs_define
class ReleaseEventRoutingRetryBatchSummary:
    """The identity and aggregate progress of a saved routing retry batch."""

    batch_id: UUID
    created_at: datetime.datetime
    item_count: int
    pending_count: int
    waiting_count: int
    queued_count: int
    stopped_count: int
    """Includes items cancelled by an operator."""
    cancellation: ReleaseEventRoutingRetryBatchCancellation | Unset = UNSET
    """The result of a request to stop pending work in a routing retry batch."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        batch_id = str(self.batch_id)

        created_at = self.created_at.isoformat()

        item_count = self.item_count

        pending_count = self.pending_count

        waiting_count = self.waiting_count

        queued_count = self.queued_count

        stopped_count = self.stopped_count

        cancellation: dict[str, Any] | Unset = UNSET
        if not isinstance(self.cancellation, Unset):
            cancellation = self.cancellation.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "batch_id": batch_id,
                "created_at": created_at,
                "item_count": item_count,
                "pending_count": pending_count,
                "waiting_count": waiting_count,
                "queued_count": queued_count,
                "stopped_count": stopped_count,
            }
        )
        if cancellation is not UNSET:
            field_dict["cancellation"] = cancellation

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_event_routing_retry_batch_cancellation import ReleaseEventRoutingRetryBatchCancellation

        d = dict(src_dict)
        batch_id = UUID(d.pop("batch_id"))

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        item_count = d.pop("item_count")

        pending_count = d.pop("pending_count")

        waiting_count = d.pop("waiting_count")

        queued_count = d.pop("queued_count")

        stopped_count = d.pop("stopped_count")

        _cancellation = d.pop("cancellation", UNSET)
        cancellation: ReleaseEventRoutingRetryBatchCancellation | Unset
        if isinstance(_cancellation, Unset):
            cancellation = UNSET
        else:
            cancellation = ReleaseEventRoutingRetryBatchCancellation.from_dict(_cancellation)

        release_event_routing_retry_batch_summary = cls(
            batch_id=batch_id,
            created_at=created_at,
            item_count=item_count,
            pending_count=pending_count,
            waiting_count=waiting_count,
            queued_count=queued_count,
            stopped_count=stopped_count,
            cancellation=cancellation,
        )

        release_event_routing_retry_batch_summary.additional_properties = d
        return release_event_routing_retry_batch_summary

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
