from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.hosted_agent_run_fanout_candidate_verdict import (
    HostedAgentRunFanoutCandidateVerdict,
    check_hosted_agent_run_fanout_candidate_verdict,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="HostedAgentRunFanoutCandidate")


@_attrs_define
class HostedAgentRunFanoutCandidate:
    """One try of a run's task."""

    run_id: UUID
    state: str
    model_spend_millicents: int
    preset: str | Unset = UNSET
    verdict: HostedAgentRunFanoutCandidateVerdict | Unset = UNSET
    """Absent until the candidate is scored. `stopped` means it had already cost more than a candidate that passed,
    under `cheapest`."""
    reason: str | Unset = UNSET
    test_run_id: UUID | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        run_id = str(self.run_id)

        state = self.state

        model_spend_millicents = self.model_spend_millicents

        preset = self.preset

        verdict: str | Unset = UNSET
        if not isinstance(self.verdict, Unset):
            verdict = self.verdict

        reason = self.reason

        test_run_id: str | Unset = UNSET
        if not isinstance(self.test_run_id, Unset):
            test_run_id = str(self.test_run_id)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "run_id": run_id,
                "state": state,
                "model_spend_millicents": model_spend_millicents,
            }
        )
        if preset is not UNSET:
            field_dict["preset"] = preset
        if verdict is not UNSET:
            field_dict["verdict"] = verdict
        if reason is not UNSET:
            field_dict["reason"] = reason
        if test_run_id is not UNSET:
            field_dict["test_run_id"] = test_run_id

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        run_id = UUID(d.pop("run_id"))

        state = d.pop("state")

        model_spend_millicents = d.pop("model_spend_millicents")

        preset = d.pop("preset", UNSET)

        _verdict = d.pop("verdict", UNSET)
        verdict: HostedAgentRunFanoutCandidateVerdict | Unset
        if isinstance(_verdict, Unset):
            verdict = UNSET
        else:
            verdict = check_hosted_agent_run_fanout_candidate_verdict(_verdict)

        reason = d.pop("reason", UNSET)

        _test_run_id = d.pop("test_run_id", UNSET)
        test_run_id: UUID | Unset
        if isinstance(_test_run_id, Unset):
            test_run_id = UNSET
        else:
            test_run_id = UUID(_test_run_id)

        hosted_agent_run_fanout_candidate = cls(
            run_id=run_id,
            state=state,
            model_spend_millicents=model_spend_millicents,
            preset=preset,
            verdict=verdict,
            reason=reason,
            test_run_id=test_run_id,
        )

        hosted_agent_run_fanout_candidate.additional_properties = d
        return hosted_agent_run_fanout_candidate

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
