from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.event_loss_gate_status import EventLossGateStatus, check_event_loss_gate_status
from ..types import UNSET, Unset

T = TypeVar("T", bound="EventLossGate")


@_attrs_define
class EventLossGate:
    """The outcome and loss budget of a production event matching check."""

    status: EventLossGateStatus
    max_event_loss: int
    lost_event_count: int
    code: str | Unset = UNSET
    """Stable decision reason on failed or inconclusive checks."""
    reason: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        max_event_loss = self.max_event_loss

        lost_event_count = self.lost_event_count

        code = self.code

        reason = self.reason

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "max_event_loss": max_event_loss,
                "lost_event_count": lost_event_count,
            }
        )
        if code is not UNSET:
            field_dict["code"] = code
        if reason is not UNSET:
            field_dict["reason"] = reason

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        status = check_event_loss_gate_status(d.pop("status"))

        max_event_loss = d.pop("max_event_loss")

        lost_event_count = d.pop("lost_event_count")

        code = d.pop("code", UNSET)

        reason = d.pop("reason", UNSET)

        event_loss_gate = cls(
            status=status,
            max_event_loss=max_event_loss,
            lost_event_count=lost_event_count,
            code=code,
            reason=reason,
        )

        event_loss_gate.additional_properties = d
        return event_loss_gate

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
