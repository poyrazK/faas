from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.workflow_agent_session_budget import WorkflowAgentSessionBudget


T = TypeVar("T", bound="WorkflowAgentSessionOptions")


@_attrs_define
class WorkflowAgentSessionOptions:
    """Lifetime and budget for a new agent session."""

    lifetime_seconds: int | Unset = 86400
    budget: WorkflowAgentSessionBudget | Unset = UNSET
    """Limits that apply across all messages of a session."""

    def to_dict(self) -> dict[str, Any]:
        lifetime_seconds = self.lifetime_seconds

        budget: dict[str, Any] | Unset = UNSET
        if not isinstance(self.budget, Unset):
            budget = self.budget.to_dict()

        field_dict: dict[str, Any] = {}

        field_dict.update({})
        if lifetime_seconds is not UNSET:
            field_dict["lifetimeSeconds"] = lifetime_seconds
        if budget is not UNSET:
            field_dict["budget"] = budget

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.workflow_agent_session_budget import WorkflowAgentSessionBudget

        d = dict(src_dict)
        lifetime_seconds = d.pop("lifetimeSeconds", UNSET)

        _budget = d.pop("budget", UNSET)
        budget: WorkflowAgentSessionBudget | Unset
        if isinstance(_budget, Unset):
            budget = UNSET
        else:
            budget = WorkflowAgentSessionBudget.from_dict(_budget)

        workflow_agent_session_options = cls(
            lifetime_seconds=lifetime_seconds,
            budget=budget,
        )

        return workflow_agent_session_options
