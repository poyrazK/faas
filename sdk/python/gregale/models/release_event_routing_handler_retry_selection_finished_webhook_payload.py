from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_event_routing_handler_retry_selection_outcome_counts import (
        ReleaseEventRoutingHandlerRetrySelectionOutcomeCounts,
    )


T = TypeVar("T", bound="ReleaseEventRoutingHandlerRetrySelectionFinishedWebhookPayload")


@_attrs_define
class ReleaseEventRoutingHandlerRetrySelectionFinishedWebhookPayload:
    """Final counts for the selected handler retries and their linked replays, sent to matching publisher app webhooks."""

    event_id: UUID
    """Stable selection completion identifier shared by recipients and delivery retries."""
    batch_id: UUID
    selection_id: UUID
    incident_id: UUID
    deployment_id: UUID
    finished_at: datetime.datetime
    """When Gregale observed the selection and its linked replays had settled."""
    counts: ReleaseEventRoutingHandlerRetrySelectionOutcomeCounts
    """Mutually exclusive final outcomes for every item in the selection."""
    results_url: str
    """Authenticated relative API URL for the saved selection."""
    dashboard_url: str | Unset = UNSET
    """Relative release dashboard URL for this exact saved selection."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        event_id = str(self.event_id)

        batch_id = str(self.batch_id)

        selection_id = str(self.selection_id)

        incident_id = str(self.incident_id)

        deployment_id = str(self.deployment_id)

        finished_at = self.finished_at.isoformat()

        counts = self.counts.to_dict()

        results_url = self.results_url

        dashboard_url = self.dashboard_url

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "event_id": event_id,
                "batch_id": batch_id,
                "selection_id": selection_id,
                "incident_id": incident_id,
                "deployment_id": deployment_id,
                "finished_at": finished_at,
                "counts": counts,
                "results_url": results_url,
            }
        )
        if dashboard_url is not UNSET:
            field_dict["dashboard_url"] = dashboard_url

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_event_routing_handler_retry_selection_outcome_counts import (
            ReleaseEventRoutingHandlerRetrySelectionOutcomeCounts,
        )

        d = dict(src_dict)
        event_id = UUID(d.pop("event_id"))

        batch_id = UUID(d.pop("batch_id"))

        selection_id = UUID(d.pop("selection_id"))

        incident_id = UUID(d.pop("incident_id"))

        deployment_id = UUID(d.pop("deployment_id"))

        finished_at = datetime.datetime.fromisoformat(d.pop("finished_at"))

        counts = ReleaseEventRoutingHandlerRetrySelectionOutcomeCounts.from_dict(d.pop("counts"))

        results_url = d.pop("results_url")

        dashboard_url = d.pop("dashboard_url", UNSET)

        release_event_routing_handler_retry_selection_finished_webhook_payload = cls(
            event_id=event_id,
            batch_id=batch_id,
            selection_id=selection_id,
            incident_id=incident_id,
            deployment_id=deployment_id,
            finished_at=finished_at,
            counts=counts,
            results_url=results_url,
            dashboard_url=dashboard_url,
        )

        release_event_routing_handler_retry_selection_finished_webhook_payload.additional_properties = d
        return release_event_routing_handler_retry_selection_finished_webhook_payload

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
