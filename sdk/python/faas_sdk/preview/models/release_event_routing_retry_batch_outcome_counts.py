from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="ReleaseEventRoutingRetryBatchOutcomeCounts")


@_attrs_define
class ReleaseEventRoutingRetryBatchOutcomeCounts:
    """Mutually exclusive outcome counts for the selected items."""

    total: int
    succeeded: int
    """The exact subscriber invocation succeeded."""
    routing_failed: int
    handler_failed: int
    """The exact subscriber invocation failed, was dead-lettered, expired, or was superseded."""
    cancelled: int
    """Cancelled by an operator, during routing, or in the subscriber."""
    filtered: int
    stopped: int
    """Stopped before requeueing for a reason other than cancellation."""
    unavailable: int
    """The exact attempt has settled with missing or inconclusive evidence."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        total = self.total

        succeeded = self.succeeded

        routing_failed = self.routing_failed

        handler_failed = self.handler_failed

        cancelled = self.cancelled

        filtered = self.filtered

        stopped = self.stopped

        unavailable = self.unavailable

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "total": total,
                "succeeded": succeeded,
                "routing_failed": routing_failed,
                "handler_failed": handler_failed,
                "cancelled": cancelled,
                "filtered": filtered,
                "stopped": stopped,
                "unavailable": unavailable,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        total = d.pop("total")

        succeeded = d.pop("succeeded")

        routing_failed = d.pop("routing_failed")

        handler_failed = d.pop("handler_failed")

        cancelled = d.pop("cancelled")

        filtered = d.pop("filtered")

        stopped = d.pop("stopped")

        unavailable = d.pop("unavailable")

        release_event_routing_retry_batch_outcome_counts = cls(
            total=total,
            succeeded=succeeded,
            routing_failed=routing_failed,
            handler_failed=handler_failed,
            cancelled=cancelled,
            filtered=filtered,
            stopped=stopped,
            unavailable=unavailable,
        )

        release_event_routing_retry_batch_outcome_counts.additional_properties = d
        return release_event_routing_retry_batch_outcome_counts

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
