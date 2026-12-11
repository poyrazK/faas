from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_event_routing_handler_retry_selection_summary_status import (
    ReleaseEventRoutingHandlerRetrySelectionSummaryStatus,
    check_release_event_routing_handler_retry_selection_summary_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_event_routing_handler_retry_selection_outcome_counts import (
        ReleaseEventRoutingHandlerRetrySelectionOutcomeCounts,
    )


T = TypeVar("T", bound="ReleaseEventRoutingHandlerRetrySelectionSummary")


@_attrs_define
class ReleaseEventRoutingHandlerRetrySelectionSummary:
    """The identity and aggregate state of an approved handler replay selection."""

    selection_id: UUID
    created_at: datetime.datetime
    item_count: int
    status: ReleaseEventRoutingHandlerRetrySelectionSummaryStatus
    results_url: str
    """Relative API URL for the exact saved selection."""
    dashboard_url: str
    """Relative release dashboard URL for the exact saved selection."""
    batch_id: UUID | Unset = UNSET
    """Routing retry batch that owns this selection."""
    needs_attention_count: int | Unset = UNSET
    """Number of failed items with no confirmed follow-up success, including items with a follow-up in progress."""
    counts: ReleaseEventRoutingHandlerRetrySelectionOutcomeCounts | Unset = UNSET
    """Mutually exclusive final outcomes for every item in the selection."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        selection_id = str(self.selection_id)

        created_at = self.created_at.isoformat()

        item_count = self.item_count

        status: str = self.status

        results_url = self.results_url

        dashboard_url = self.dashboard_url

        batch_id: str | Unset = UNSET
        if not isinstance(self.batch_id, Unset):
            batch_id = str(self.batch_id)

        needs_attention_count = self.needs_attention_count

        counts: dict[str, Any] | Unset = UNSET
        if not isinstance(self.counts, Unset):
            counts = self.counts.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "selection_id": selection_id,
                "created_at": created_at,
                "item_count": item_count,
                "status": status,
                "results_url": results_url,
                "dashboard_url": dashboard_url,
            }
        )
        if batch_id is not UNSET:
            field_dict["batch_id"] = batch_id
        if needs_attention_count is not UNSET:
            field_dict["needs_attention_count"] = needs_attention_count
        if counts is not UNSET:
            field_dict["counts"] = counts

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_event_routing_handler_retry_selection_outcome_counts import (
            ReleaseEventRoutingHandlerRetrySelectionOutcomeCounts,
        )

        d = dict(src_dict)
        selection_id = UUID(d.pop("selection_id"))

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        item_count = d.pop("item_count")

        status = check_release_event_routing_handler_retry_selection_summary_status(d.pop("status"))

        results_url = d.pop("results_url")

        dashboard_url = d.pop("dashboard_url")

        _batch_id = d.pop("batch_id", UNSET)
        batch_id: UUID | Unset
        if isinstance(_batch_id, Unset):
            batch_id = UNSET
        else:
            batch_id = UUID(_batch_id)

        needs_attention_count = d.pop("needs_attention_count", UNSET)

        _counts = d.pop("counts", UNSET)
        counts: ReleaseEventRoutingHandlerRetrySelectionOutcomeCounts | Unset
        if isinstance(_counts, Unset):
            counts = UNSET
        else:
            counts = ReleaseEventRoutingHandlerRetrySelectionOutcomeCounts.from_dict(_counts)

        release_event_routing_handler_retry_selection_summary = cls(
            selection_id=selection_id,
            created_at=created_at,
            item_count=item_count,
            status=status,
            results_url=results_url,
            dashboard_url=dashboard_url,
            batch_id=batch_id,
            needs_attention_count=needs_attention_count,
            counts=counts,
        )

        release_event_routing_handler_retry_selection_summary.additional_properties = d
        return release_event_routing_handler_retry_selection_summary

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
