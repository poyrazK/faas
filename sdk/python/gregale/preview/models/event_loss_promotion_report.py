from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.event_loss_canary_hold import EventLossCanaryHold
    from ..models.event_loss_gate import EventLossGate
    from ..models.event_routing_impact_response import EventRoutingImpactResponse


T = TypeVar("T", bound="EventLossPromotionReport")


@_attrs_define
class EventLossPromotionReport:
    """Retained-event evidence and the gate decision for a production promotion."""

    deployment_id: str
    active_sha256: str
    """Fingerprint of the active matching configuration."""
    proposed_sha256: str
    """Fingerprint of the stored release subscription declaration."""
    gate: EventLossGate
    """The outcome and loss budget of a production event matching check."""
    history: EventRoutingImpactResponse
    """How a proposed subscription set changes matches in the retained production sample."""
    min_events: int | Unset = UNSET
    """For cumulative canaries, the minimum number of events to examine. The history covers the canary so far and
    is truncated while receipts are waiting to be checked."""
    hold: EventLossCanaryHold | Unset = UNSET
    """An active cumulative event loss hold or the hold that led to automatic rollback."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        deployment_id = self.deployment_id

        active_sha256 = self.active_sha256

        proposed_sha256 = self.proposed_sha256

        gate = self.gate.to_dict()

        history = self.history.to_dict()

        min_events = self.min_events

        hold: dict[str, Any] | Unset = UNSET
        if not isinstance(self.hold, Unset):
            hold = self.hold.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "deployment_id": deployment_id,
                "active_sha256": active_sha256,
                "proposed_sha256": proposed_sha256,
                "gate": gate,
                "history": history,
            }
        )
        if min_events is not UNSET:
            field_dict["min_events"] = min_events
        if hold is not UNSET:
            field_dict["hold"] = hold

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.event_loss_canary_hold import EventLossCanaryHold
        from ..models.event_loss_gate import EventLossGate
        from ..models.event_routing_impact_response import EventRoutingImpactResponse

        d = dict(src_dict)
        deployment_id = d.pop("deployment_id")

        active_sha256 = d.pop("active_sha256")

        proposed_sha256 = d.pop("proposed_sha256")

        gate = EventLossGate.from_dict(d.pop("gate"))

        history = EventRoutingImpactResponse.from_dict(d.pop("history"))

        min_events = d.pop("min_events", UNSET)

        _hold = d.pop("hold", UNSET)
        hold: EventLossCanaryHold | Unset
        if isinstance(_hold, Unset):
            hold = UNSET
        else:
            hold = EventLossCanaryHold.from_dict(_hold)

        event_loss_promotion_report = cls(
            deployment_id=deployment_id,
            active_sha256=active_sha256,
            proposed_sha256=proposed_sha256,
            gate=gate,
            history=history,
            min_events=min_events,
            hold=hold,
        )

        event_loss_promotion_report.additional_properties = d
        return event_loss_promotion_report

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
