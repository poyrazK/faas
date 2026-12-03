from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, Self, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_event_routing_recovery_finished_webhook_payload_outcome import (
    ReleaseEventRoutingRecoveryFinishedWebhookPayloadOutcome,
    check_release_event_routing_recovery_finished_webhook_payload_outcome,
)
from ..models.release_event_routing_recovery_finished_webhook_payload_stage import (
    ReleaseEventRoutingRecoveryFinishedWebhookPayloadStage,
    check_release_event_routing_recovery_finished_webhook_payload_stage,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="ReleaseEventRoutingRecoveryFinishedWebhookPayload")


@_attrs_define
class ReleaseEventRoutingRecoveryFinishedWebhookPayload:
    """Saved terminal routing or handler outcome for one approved backfill item on a watched receipt."""

    watch_id: UUID
    incident_id: UUID
    deployment_id: UUID
    job_id: UUID
    event_source: str
    event_id: str
    """ The original receipt’s event identifier. """
    accepted_at: datetime.datetime
    outcome: ReleaseEventRoutingRecoveryFinishedWebhookPayloadOutcome
    attempts: int
    recorded_at: datetime.datetime
    item_url: str
    review_url: str
    stage: ReleaseEventRoutingRecoveryFinishedWebhookPayloadStage | Unset = UNSET
    """ Phase that recorded the terminal result. Present on newly generated notices. """
    routing_reason: str | Unset = UNSET
    """ Stable reason code for a terminal routing outcome. """
    completed_at: datetime.datetime | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        watch_id = str(self.watch_id)

        incident_id = str(self.incident_id)

        deployment_id = str(self.deployment_id)

        job_id = str(self.job_id)

        event_source = self.event_source

        event_id = self.event_id

        accepted_at = self.accepted_at.isoformat()

        outcome: str = self.outcome

        attempts = self.attempts

        recorded_at = self.recorded_at.isoformat()

        item_url = self.item_url

        review_url = self.review_url

        stage: str | Unset = UNSET
        if not isinstance(self.stage, Unset):
            stage = self.stage

        routing_reason = self.routing_reason

        completed_at: str | Unset = UNSET
        if not isinstance(self.completed_at, Unset):
            completed_at = self.completed_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "watch_id": watch_id,
                "incident_id": incident_id,
                "deployment_id": deployment_id,
                "job_id": job_id,
                "event_source": event_source,
                "event_id": event_id,
                "accepted_at": accepted_at,
                "outcome": outcome,
                "attempts": attempts,
                "recorded_at": recorded_at,
                "item_url": item_url,
                "review_url": review_url,
            }
        )
        if stage is not UNSET:
            field_dict["stage"] = stage
        if routing_reason is not UNSET:
            field_dict["routing_reason"] = routing_reason
        if completed_at is not UNSET:
            field_dict["completed_at"] = completed_at

        return field_dict

    @classmethod
    def from_dict(cls, src_dict: Mapping[str, Any]) -> Self:
        d = dict(src_dict)
        watch_id = UUID(d.pop("watch_id"))

        incident_id = UUID(d.pop("incident_id"))

        deployment_id = UUID(d.pop("deployment_id"))

        job_id = UUID(d.pop("job_id"))

        event_source = d.pop("event_source")

        event_id = d.pop("event_id")

        accepted_at = datetime.datetime.fromisoformat(d.pop("accepted_at"))

        outcome = check_release_event_routing_recovery_finished_webhook_payload_outcome(d.pop("outcome"))

        attempts = d.pop("attempts")

        recorded_at = datetime.datetime.fromisoformat(d.pop("recorded_at"))

        item_url = d.pop("item_url")

        review_url = d.pop("review_url")

        _stage = d.pop("stage", UNSET)
        stage: ReleaseEventRoutingRecoveryFinishedWebhookPayloadStage | Unset
        if isinstance(_stage, Unset):
            stage = UNSET
        else:
            stage = check_release_event_routing_recovery_finished_webhook_payload_stage(_stage)

        routing_reason = d.pop("routing_reason", UNSET)

        _completed_at = d.pop("completed_at", UNSET)
        completed_at: datetime.datetime | Unset
        if isinstance(_completed_at, Unset):
            completed_at = UNSET
        else:
            completed_at = datetime.datetime.fromisoformat(_completed_at)

        release_event_routing_recovery_finished_webhook_payload = cls(
            watch_id=watch_id,
            incident_id=incident_id,
            deployment_id=deployment_id,
            job_id=job_id,
            event_source=event_source,
            event_id=event_id,
            accepted_at=accepted_at,
            outcome=outcome,
            attempts=attempts,
            recorded_at=recorded_at,
            item_url=item_url,
            review_url=review_url,
            stage=stage,
            routing_reason=routing_reason,
            completed_at=completed_at,
        )

        release_event_routing_recovery_finished_webhook_payload.additional_properties = d
        return release_event_routing_recovery_finished_webhook_payload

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
