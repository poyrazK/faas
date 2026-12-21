from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.hosted_agent_decision_decision import HostedAgentDecisionDecision, check_hosted_agent_decision_decision
from ..types import UNSET, Unset

T = TypeVar("T", bound="HostedAgentDecision")


@_attrs_define
class HostedAgentDecision:
    """A decision on one tool request."""

    decision: HostedAgentDecisionDecision
    note: str | Unset = UNSET
    """Recorded with the decision, at most 1024 UTF-8 bytes."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        decision: str = self.decision

        note = self.note

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "decision": decision,
            }
        )
        if note is not UNSET:
            field_dict["note"] = note

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        decision = check_hosted_agent_decision_decision(d.pop("decision"))

        note = d.pop("note", UNSET)

        hosted_agent_decision = cls(
            decision=decision,
            note=note,
        )

        hosted_agent_decision.additional_properties = d
        return hosted_agent_decision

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
