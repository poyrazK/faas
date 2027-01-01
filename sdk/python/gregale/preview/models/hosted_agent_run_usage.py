from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="HostedAgentRunUsage")


@_attrs_define
class HostedAgentRunUsage:
    """What a hosted run has used so far. Only reading one run returns it."""

    model_spend_millicents: int
    model_calls: int
    tool_calls: int
    refused_tool_calls: int
    model_budget_millicents: int | Unset = UNSET
    """The run's model spend cap, once it is running."""
    refused_model_calls: int | Unset = UNSET
    """Model calls that Gregale refused, such as over a daily limit. Absent when there are none."""
    boot_ms: int | Unset = UNSET
    peak_memory_mb: int | Unset = UNSET
    """Set once the run's VM has stopped."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        model_spend_millicents = self.model_spend_millicents

        model_calls = self.model_calls

        tool_calls = self.tool_calls

        refused_tool_calls = self.refused_tool_calls

        model_budget_millicents = self.model_budget_millicents

        refused_model_calls = self.refused_model_calls

        boot_ms = self.boot_ms

        peak_memory_mb = self.peak_memory_mb

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "model_spend_millicents": model_spend_millicents,
                "model_calls": model_calls,
                "tool_calls": tool_calls,
                "refused_tool_calls": refused_tool_calls,
            }
        )
        if model_budget_millicents is not UNSET:
            field_dict["model_budget_millicents"] = model_budget_millicents
        if refused_model_calls is not UNSET:
            field_dict["refused_model_calls"] = refused_model_calls
        if boot_ms is not UNSET:
            field_dict["boot_ms"] = boot_ms
        if peak_memory_mb is not UNSET:
            field_dict["peak_memory_mb"] = peak_memory_mb

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        model_spend_millicents = d.pop("model_spend_millicents")

        model_calls = d.pop("model_calls")

        tool_calls = d.pop("tool_calls")

        refused_tool_calls = d.pop("refused_tool_calls")

        model_budget_millicents = d.pop("model_budget_millicents", UNSET)

        refused_model_calls = d.pop("refused_model_calls", UNSET)

        boot_ms = d.pop("boot_ms", UNSET)

        peak_memory_mb = d.pop("peak_memory_mb", UNSET)

        hosted_agent_run_usage = cls(
            model_spend_millicents=model_spend_millicents,
            model_calls=model_calls,
            tool_calls=tool_calls,
            refused_tool_calls=refused_tool_calls,
            model_budget_millicents=model_budget_millicents,
            refused_model_calls=refused_model_calls,
            boot_ms=boot_ms,
            peak_memory_mb=peak_memory_mb,
        )

        hosted_agent_run_usage.additional_properties = d
        return hosted_agent_run_usage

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
