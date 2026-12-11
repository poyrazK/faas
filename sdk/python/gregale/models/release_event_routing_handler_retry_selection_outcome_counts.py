from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="ReleaseEventRoutingHandlerRetrySelectionOutcomeCounts")


@_attrs_define
class ReleaseEventRoutingHandlerRetrySelectionOutcomeCounts:
    """Mutually exclusive final outcomes for every item in the selection."""

    total: int
    succeeded: int
    """The linked replay succeeded."""
    failed: int
    """The linked replay failed, was dead-lettered, expired, or was superseded."""
    cancelled: int
    """The selected item or its linked replay was cancelled."""
    skipped: int
    """The item stopped before linking a replay for a reason other than cancellation."""
    unavailable: int
    """The linked replay settled with missing or inconclusive evidence."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        total = self.total

        succeeded = self.succeeded

        failed = self.failed

        cancelled = self.cancelled

        skipped = self.skipped

        unavailable = self.unavailable

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "total": total,
                "succeeded": succeeded,
                "failed": failed,
                "cancelled": cancelled,
                "skipped": skipped,
                "unavailable": unavailable,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        total = d.pop("total")

        succeeded = d.pop("succeeded")

        failed = d.pop("failed")

        cancelled = d.pop("cancelled")

        skipped = d.pop("skipped")

        unavailable = d.pop("unavailable")

        release_event_routing_handler_retry_selection_outcome_counts = cls(
            total=total,
            succeeded=succeeded,
            failed=failed,
            cancelled=cancelled,
            skipped=skipped,
            unavailable=unavailable,
        )

        release_event_routing_handler_retry_selection_outcome_counts.additional_properties = d
        return release_event_routing_handler_retry_selection_outcome_counts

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
