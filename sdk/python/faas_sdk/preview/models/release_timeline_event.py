from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_timeline_event_kind import ReleaseTimelineEventKind, check_release_timeline_event_kind
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_event_routing_receipt_watch import ReleaseEventRoutingReceiptWatch
    from ..models.rollout_decision import RolloutDecision


T = TypeVar("T", bound="ReleaseTimelineEvent")


@_attrs_define
class ReleaseTimelineEvent:
    """One thing that happened to a release."""

    at: datetime.datetime
    kind: ReleaseTimelineEventKind
    summary: str
    """What happened, in one sentence."""
    actor: str | Unset = UNSET
    """A person's email, or Gregale for automatic steps."""
    routing_incident_id: UUID | Unset = UNSET
    """Incident identifier for the delivery impact report."""
    routing_receipt_watch: ReleaseEventRoutingReceiptWatch | Unset = UNSET
    """A saved watch that tracks changes to the evidence for an unresolved receipt."""
    traffic_percent: int | Unset = UNSET
    """The release's traffic share after this event."""
    repeats: int | Unset = UNSET
    """Further holds with the same rule this event stands for."""
    decision: RolloutDecision | Unset = UNSET
    """Evidence behind one decision about a rollout: why a canary stage advanced, is held, or was aborted. Worker
    decisions contain aggregates. Control-plane decisions can also include retained-event evidence."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        at = self.at.isoformat()

        kind: str = self.kind

        summary = self.summary

        actor = self.actor

        routing_incident_id: str | Unset = UNSET
        if not isinstance(self.routing_incident_id, Unset):
            routing_incident_id = str(self.routing_incident_id)

        routing_receipt_watch: dict[str, Any] | Unset = UNSET
        if not isinstance(self.routing_receipt_watch, Unset):
            routing_receipt_watch = self.routing_receipt_watch.to_dict()

        traffic_percent = self.traffic_percent

        repeats = self.repeats

        decision: dict[str, Any] | Unset = UNSET
        if not isinstance(self.decision, Unset):
            decision = self.decision.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "at": at,
                "kind": kind,
                "summary": summary,
            }
        )
        if actor is not UNSET:
            field_dict["actor"] = actor
        if routing_incident_id is not UNSET:
            field_dict["routing_incident_id"] = routing_incident_id
        if routing_receipt_watch is not UNSET:
            field_dict["routing_receipt_watch"] = routing_receipt_watch
        if traffic_percent is not UNSET:
            field_dict["traffic_percent"] = traffic_percent
        if repeats is not UNSET:
            field_dict["repeats"] = repeats
        if decision is not UNSET:
            field_dict["decision"] = decision

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_event_routing_receipt_watch import ReleaseEventRoutingReceiptWatch
        from ..models.rollout_decision import RolloutDecision

        d = dict(src_dict)
        at = datetime.datetime.fromisoformat(d.pop("at"))

        kind = check_release_timeline_event_kind(d.pop("kind"))

        summary = d.pop("summary")

        actor = d.pop("actor", UNSET)

        _routing_incident_id = d.pop("routing_incident_id", UNSET)
        routing_incident_id: UUID | Unset
        if isinstance(_routing_incident_id, Unset):
            routing_incident_id = UNSET
        else:
            routing_incident_id = UUID(_routing_incident_id)

        _routing_receipt_watch = d.pop("routing_receipt_watch", UNSET)
        routing_receipt_watch: ReleaseEventRoutingReceiptWatch | Unset
        if isinstance(_routing_receipt_watch, Unset):
            routing_receipt_watch = UNSET
        else:
            routing_receipt_watch = ReleaseEventRoutingReceiptWatch.from_dict(_routing_receipt_watch)

        traffic_percent = d.pop("traffic_percent", UNSET)

        repeats = d.pop("repeats", UNSET)

        _decision = d.pop("decision", UNSET)
        decision: RolloutDecision | Unset
        if isinstance(_decision, Unset):
            decision = UNSET
        else:
            decision = RolloutDecision.from_dict(_decision)

        release_timeline_event = cls(
            at=at,
            kind=kind,
            summary=summary,
            actor=actor,
            routing_incident_id=routing_incident_id,
            routing_receipt_watch=routing_receipt_watch,
            traffic_percent=traffic_percent,
            repeats=repeats,
            decision=decision,
        )

        release_timeline_event.additional_properties = d
        return release_timeline_event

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
