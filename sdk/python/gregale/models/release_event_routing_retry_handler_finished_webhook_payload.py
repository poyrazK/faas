from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.release_event_routing_retry_batch_handler_replay import ReleaseEventRoutingRetryBatchHandlerReplay
    from ..models.release_event_routing_retry_handler_finished_item import ReleaseEventRoutingRetryHandlerFinishedItem


T = TypeVar("T", bound="ReleaseEventRoutingRetryHandlerFinishedWebhookPayload")


@_attrs_define
class ReleaseEventRoutingRetryHandlerFinishedWebhookPayload:
    """Saved outcomes for the original subscriber invocation and its completed replay, sent to matching publisher app
    webhooks.

    """

    event_id: UUID
    """Stable completion identifier shared by recipients and delivery retries."""
    batch_id: UUID
    incident_id: UUID
    deployment_id: UUID
    finished_at: datetime.datetime
    """When Gregale recorded the replay’s terminal outcome."""
    item: ReleaseEventRoutingRetryHandlerFinishedItem
    """The exact batch item that linked the replay to the original subscriber invocation."""
    original: ReleaseEventRoutingRetryBatchHandlerReplay
    """A subscriber invocation identifier and its observed execution outcome."""
    replay: ReleaseEventRoutingRetryBatchHandlerReplay
    """A subscriber invocation identifier and its observed execution outcome."""
    results_url: str
    """Authenticated relative URL for the batch that contains this completed handler replay."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        event_id = str(self.event_id)

        batch_id = str(self.batch_id)

        incident_id = str(self.incident_id)

        deployment_id = str(self.deployment_id)

        finished_at = self.finished_at.isoformat()

        item = self.item.to_dict()

        original = self.original.to_dict()

        replay = self.replay.to_dict()

        results_url = self.results_url

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "event_id": event_id,
                "batch_id": batch_id,
                "incident_id": incident_id,
                "deployment_id": deployment_id,
                "finished_at": finished_at,
                "item": item,
                "original": original,
                "replay": replay,
                "results_url": results_url,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_event_routing_retry_batch_handler_replay import ReleaseEventRoutingRetryBatchHandlerReplay
        from ..models.release_event_routing_retry_handler_finished_item import (
            ReleaseEventRoutingRetryHandlerFinishedItem,
        )

        d = dict(src_dict)
        event_id = UUID(d.pop("event_id"))

        batch_id = UUID(d.pop("batch_id"))

        incident_id = UUID(d.pop("incident_id"))

        deployment_id = UUID(d.pop("deployment_id"))

        finished_at = datetime.datetime.fromisoformat(d.pop("finished_at"))

        item = ReleaseEventRoutingRetryHandlerFinishedItem.from_dict(d.pop("item"))

        original = ReleaseEventRoutingRetryBatchHandlerReplay.from_dict(d.pop("original"))

        replay = ReleaseEventRoutingRetryBatchHandlerReplay.from_dict(d.pop("replay"))

        results_url = d.pop("results_url")

        release_event_routing_retry_handler_finished_webhook_payload = cls(
            event_id=event_id,
            batch_id=batch_id,
            incident_id=incident_id,
            deployment_id=deployment_id,
            finished_at=finished_at,
            item=item,
            original=original,
            replay=replay,
            results_url=results_url,
        )

        release_event_routing_retry_handler_finished_webhook_payload.additional_properties = d
        return release_event_routing_retry_handler_finished_webhook_payload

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
