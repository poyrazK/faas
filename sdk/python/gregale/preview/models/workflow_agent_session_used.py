from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="WorkflowAgentSessionUsed")


@_attrs_define
class WorkflowAgentSessionUsed:
    tokens: int
    estimated_cost_usd: float
    tool_calls: int
    sandbox_jobs: int
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        tokens = self.tokens

        estimated_cost_usd = self.estimated_cost_usd

        tool_calls = self.tool_calls

        sandbox_jobs = self.sandbox_jobs

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "tokens": tokens,
                "estimatedCostUSD": estimated_cost_usd,
                "toolCalls": tool_calls,
                "sandboxJobs": sandbox_jobs,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        tokens = d.pop("tokens")

        estimated_cost_usd = d.pop("estimatedCostUSD")

        tool_calls = d.pop("toolCalls")

        sandbox_jobs = d.pop("sandboxJobs")

        workflow_agent_session_used = cls(
            tokens=tokens,
            estimated_cost_usd=estimated_cost_usd,
            tool_calls=tool_calls,
            sandbox_jobs=sandbox_jobs,
        )

        workflow_agent_session_used.additional_properties = d
        return workflow_agent_session_used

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
