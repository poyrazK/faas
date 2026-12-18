from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define

from ..types import UNSET, Unset

T = TypeVar("T", bound="WorkflowAgentSessionBudget")


@_attrs_define
class WorkflowAgentSessionBudget:
    """Limits that apply across all messages of a session."""

    max_runs: int | Unset = 10
    max_tokens: int | Unset = UNSET
    max_tool_calls: int | Unset = UNSET
    max_sandbox_jobs: int | Unset = UNSET
    max_cost_usd: float | Unset = UNSET

    def to_dict(self) -> dict[str, Any]:
        max_runs = self.max_runs

        max_tokens = self.max_tokens

        max_tool_calls = self.max_tool_calls

        max_sandbox_jobs = self.max_sandbox_jobs

        max_cost_usd = self.max_cost_usd

        field_dict: dict[str, Any] = {}

        field_dict.update({})
        if max_runs is not UNSET:
            field_dict["maxRuns"] = max_runs
        if max_tokens is not UNSET:
            field_dict["maxTokens"] = max_tokens
        if max_tool_calls is not UNSET:
            field_dict["maxToolCalls"] = max_tool_calls
        if max_sandbox_jobs is not UNSET:
            field_dict["maxSandboxJobs"] = max_sandbox_jobs
        if max_cost_usd is not UNSET:
            field_dict["maxCostUSD"] = max_cost_usd

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        max_runs = d.pop("maxRuns", UNSET)

        max_tokens = d.pop("maxTokens", UNSET)

        max_tool_calls = d.pop("maxToolCalls", UNSET)

        max_sandbox_jobs = d.pop("maxSandboxJobs", UNSET)

        max_cost_usd = d.pop("maxCostUSD", UNSET)

        workflow_agent_session_budget = cls(
            max_runs=max_runs,
            max_tokens=max_tokens,
            max_tool_calls=max_tool_calls,
            max_sandbox_jobs=max_sandbox_jobs,
            max_cost_usd=max_cost_usd,
        )

        return workflow_agent_session_budget
