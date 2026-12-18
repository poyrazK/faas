from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.workflow_agent_session_state import WorkflowAgentSessionState, check_workflow_agent_session_state
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.workflow_agent_session_budget import WorkflowAgentSessionBudget
    from ..models.workflow_agent_session_used import WorkflowAgentSessionUsed
    from ..models.workflow_agent_turn import WorkflowAgentTurn


T = TypeVar("T", bound="WorkflowAgentSession")


@_attrs_define
class WorkflowAgentSession:
    """A persistent agent session with its state, turns, budget and usage."""

    id: UUID
    state: WorkflowAgentSessionState
    expires_at: datetime.datetime
    budget: WorkflowAgentSessionBudget
    """Limits that apply across all messages of a session."""
    turns: list[WorkflowAgentTurn]
    used: WorkflowAgentSessionUsed
    snapshot_id: UUID | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        state: str = self.state

        expires_at = self.expires_at.isoformat()

        budget = self.budget.to_dict()

        turns = []
        for turns_item_data in self.turns:
            turns_item = turns_item_data.to_dict()
            turns.append(turns_item)

        used = self.used.to_dict()

        snapshot_id: str | Unset = UNSET
        if not isinstance(self.snapshot_id, Unset):
            snapshot_id = str(self.snapshot_id)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "state": state,
                "expiresAt": expires_at,
                "budget": budget,
                "turns": turns,
                "used": used,
            }
        )
        if snapshot_id is not UNSET:
            field_dict["snapshotId"] = snapshot_id

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.workflow_agent_session_budget import WorkflowAgentSessionBudget
        from ..models.workflow_agent_session_used import WorkflowAgentSessionUsed
        from ..models.workflow_agent_turn import WorkflowAgentTurn

        d = dict(src_dict)
        id = UUID(d.pop("id"))

        state = check_workflow_agent_session_state(d.pop("state"))

        expires_at = datetime.datetime.fromisoformat(d.pop("expiresAt"))

        budget = WorkflowAgentSessionBudget.from_dict(d.pop("budget"))

        turns = []
        _turns = d.pop("turns")
        for turns_item_data in _turns:
            turns_item = WorkflowAgentTurn.from_dict(turns_item_data)

            turns.append(turns_item)

        used = WorkflowAgentSessionUsed.from_dict(d.pop("used"))

        _snapshot_id = d.pop("snapshotId", UNSET)
        snapshot_id: UUID | Unset
        if isinstance(_snapshot_id, Unset):
            snapshot_id = UNSET
        else:
            snapshot_id = UUID(_snapshot_id)

        workflow_agent_session = cls(
            id=id,
            state=state,
            expires_at=expires_at,
            budget=budget,
            turns=turns,
            used=used,
            snapshot_id=snapshot_id,
        )

        workflow_agent_session.additional_properties = d
        return workflow_agent_session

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
