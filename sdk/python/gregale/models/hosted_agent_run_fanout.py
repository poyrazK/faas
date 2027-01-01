from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.hosted_agent_run_fanout_pick import HostedAgentRunFanoutPick, check_hosted_agent_run_fanout_pick
from ..models.hosted_agent_run_fanout_picked_by import (
    HostedAgentRunFanoutPickedBy,
    check_hosted_agent_run_fanout_picked_by,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.hosted_agent_run_fanout_candidate import HostedAgentRunFanoutCandidate


T = TypeVar("T", bound="HostedAgentRunFanout")


@_attrs_define
class HostedAgentRunFanout:
    """The candidates of a run that tries its task several times, and which one won."""

    pick: HostedAgentRunFanoutPick
    candidates: list[HostedAgentRunFanoutCandidate]
    count: int | Unset = UNSET
    """How many candidates it may run. Under `escalate`, `candidates` lists only those that were started."""
    ai_budget_millicents: int | Unset = UNSET
    """Model spend cap for all the runs together."""
    judge_run_id: UUID | Unset = UNSET
    winner_run_id: UUID | Unset = UNSET
    automatic_winner_run_id: UUID | Unset = UNSET
    """The winner a person replaced. Absent when nobody did, or when no candidate had passed."""
    picked_by: HostedAgentRunFanoutPickedBy | Unset = UNSET
    """How the winner was found. `only` means one candidate passed; `person` means it was chosen after the run had
    ended."""
    reason: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        pick: str = self.pick

        candidates = []
        for candidates_item_data in self.candidates:
            candidates_item = candidates_item_data.to_dict()
            candidates.append(candidates_item)

        count = self.count

        ai_budget_millicents = self.ai_budget_millicents

        judge_run_id: str | Unset = UNSET
        if not isinstance(self.judge_run_id, Unset):
            judge_run_id = str(self.judge_run_id)

        winner_run_id: str | Unset = UNSET
        if not isinstance(self.winner_run_id, Unset):
            winner_run_id = str(self.winner_run_id)

        automatic_winner_run_id: str | Unset = UNSET
        if not isinstance(self.automatic_winner_run_id, Unset):
            automatic_winner_run_id = str(self.automatic_winner_run_id)

        picked_by: str | Unset = UNSET
        if not isinstance(self.picked_by, Unset):
            picked_by = self.picked_by

        reason = self.reason

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "pick": pick,
                "candidates": candidates,
            }
        )
        if count is not UNSET:
            field_dict["count"] = count
        if ai_budget_millicents is not UNSET:
            field_dict["ai_budget_millicents"] = ai_budget_millicents
        if judge_run_id is not UNSET:
            field_dict["judge_run_id"] = judge_run_id
        if winner_run_id is not UNSET:
            field_dict["winner_run_id"] = winner_run_id
        if automatic_winner_run_id is not UNSET:
            field_dict["automatic_winner_run_id"] = automatic_winner_run_id
        if picked_by is not UNSET:
            field_dict["picked_by"] = picked_by
        if reason is not UNSET:
            field_dict["reason"] = reason

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.hosted_agent_run_fanout_candidate import HostedAgentRunFanoutCandidate

        d = dict(src_dict)
        pick = check_hosted_agent_run_fanout_pick(d.pop("pick"))

        candidates = []
        _candidates = d.pop("candidates")
        for candidates_item_data in _candidates:
            candidates_item = HostedAgentRunFanoutCandidate.from_dict(candidates_item_data)

            candidates.append(candidates_item)

        count = d.pop("count", UNSET)

        ai_budget_millicents = d.pop("ai_budget_millicents", UNSET)

        _judge_run_id = d.pop("judge_run_id", UNSET)
        judge_run_id: UUID | Unset
        if isinstance(_judge_run_id, Unset):
            judge_run_id = UNSET
        else:
            judge_run_id = UUID(_judge_run_id)

        _winner_run_id = d.pop("winner_run_id", UNSET)
        winner_run_id: UUID | Unset
        if isinstance(_winner_run_id, Unset):
            winner_run_id = UNSET
        else:
            winner_run_id = UUID(_winner_run_id)

        _automatic_winner_run_id = d.pop("automatic_winner_run_id", UNSET)
        automatic_winner_run_id: UUID | Unset
        if isinstance(_automatic_winner_run_id, Unset):
            automatic_winner_run_id = UNSET
        else:
            automatic_winner_run_id = UUID(_automatic_winner_run_id)

        _picked_by = d.pop("picked_by", UNSET)
        picked_by: HostedAgentRunFanoutPickedBy | Unset
        if isinstance(_picked_by, Unset):
            picked_by = UNSET
        else:
            picked_by = check_hosted_agent_run_fanout_picked_by(_picked_by)

        reason = d.pop("reason", UNSET)

        hosted_agent_run_fanout = cls(
            pick=pick,
            candidates=candidates,
            count=count,
            ai_budget_millicents=ai_budget_millicents,
            judge_run_id=judge_run_id,
            winner_run_id=winner_run_id,
            automatic_winner_run_id=automatic_winner_run_id,
            picked_by=picked_by,
            reason=reason,
        )

        hosted_agent_run_fanout.additional_properties = d
        return hosted_agent_run_fanout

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
