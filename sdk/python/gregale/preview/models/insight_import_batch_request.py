from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.insight_import_event import InsightImportEvent


T = TypeVar("T", bound="InsightImportBatchRequest")


@_attrs_define
class InsightImportBatchRequest:
    """One numbered batch of an import's events."""

    batch: int
    events: list[InsightImportEvent]
    """Only the last batch may be empty."""
    last: bool | Unset = UNSET
    """Completes the import."""

    def to_dict(self) -> dict[str, Any]:
        batch = self.batch

        events = []
        for events_item_data in self.events:
            events_item = events_item_data.to_dict()
            events.append(events_item)

        last = self.last

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "batch": batch,
                "events": events,
            }
        )
        if last is not UNSET:
            field_dict["last"] = last

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.insight_import_event import InsightImportEvent

        d = dict(src_dict)
        batch = d.pop("batch")

        events = []
        _events = d.pop("events")
        for events_item_data in _events:
            events_item = InsightImportEvent.from_dict(events_item_data)

            events.append(events_item)

        last = d.pop("last", UNSET)

        insight_import_batch_request = cls(
            batch=batch,
            events=events,
            last=last,
        )

        return insight_import_batch_request
