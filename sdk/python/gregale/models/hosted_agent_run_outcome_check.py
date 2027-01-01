from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.hosted_agent_run_outcome_check_state import (
    HostedAgentRunOutcomeCheckState,
    check_hosted_agent_run_outcome_check_state,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.hosted_agent_outcome import HostedAgentOutcome


T = TypeVar("T", bound="HostedAgentRunOutcomeCheck")


@_attrs_define
class HostedAgentRunOutcomeCheck:
    """One outcome check of a hosted run, declared in the agent's gregale.yaml."""

    name: str
    state: HostedAgentRunOutcomeCheckState
    attempts: int
    """How often the check was tried."""
    advisory: bool | Unset = UNSET
    """True when the check is only reported and never changes how the run ends. Absent otherwise."""
    outcome: HostedAgentOutcome | Unset = UNSET
    """How a finished hosted run ended."""
    finished_at: datetime.datetime | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        name = self.name

        state: str = self.state

        attempts = self.attempts

        advisory = self.advisory

        outcome: dict[str, Any] | Unset = UNSET
        if not isinstance(self.outcome, Unset):
            outcome = self.outcome.to_dict()

        finished_at: str | Unset = UNSET
        if not isinstance(self.finished_at, Unset):
            finished_at = self.finished_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "name": name,
                "state": state,
                "attempts": attempts,
            }
        )
        if advisory is not UNSET:
            field_dict["advisory"] = advisory
        if outcome is not UNSET:
            field_dict["outcome"] = outcome
        if finished_at is not UNSET:
            field_dict["finished_at"] = finished_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.hosted_agent_outcome import HostedAgentOutcome

        d = dict(src_dict)
        name = d.pop("name")

        state = check_hosted_agent_run_outcome_check_state(d.pop("state"))

        attempts = d.pop("attempts")

        advisory = d.pop("advisory", UNSET)

        _outcome = d.pop("outcome", UNSET)
        outcome: HostedAgentOutcome | Unset
        if isinstance(_outcome, Unset):
            outcome = UNSET
        else:
            outcome = HostedAgentOutcome.from_dict(_outcome)

        _finished_at = d.pop("finished_at", UNSET)
        finished_at: datetime.datetime | Unset
        if isinstance(_finished_at, Unset):
            finished_at = UNSET
        else:
            finished_at = datetime.datetime.fromisoformat(_finished_at)

        hosted_agent_run_outcome_check = cls(
            name=name,
            state=state,
            attempts=attempts,
            advisory=advisory,
            outcome=outcome,
            finished_at=finished_at,
        )

        hosted_agent_run_outcome_check.additional_properties = d
        return hosted_agent_run_outcome_check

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
