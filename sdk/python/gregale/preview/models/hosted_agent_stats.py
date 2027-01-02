from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.hosted_agent_preset_stats import HostedAgentPresetStats
    from ..models.hosted_agent_score_stats import HostedAgentScoreStats
    from ..models.hosted_agent_tool_stats import HostedAgentToolStats
    from ..models.hosted_agent_version_stats import HostedAgentVersionStats


T = TypeVar("T", bound="HostedAgentStats")


@_attrs_define
class HostedAgentStats:
    """How a hosted agent's finished runs went since a time, by version and by tool."""

    agent: str
    since: datetime.datetime
    runs: int
    versions: list[HostedAgentVersionStats]
    tool_runs: int
    tools: list[HostedAgentToolStats]
    scores: list[HostedAgentScoreStats] | Unset = UNSET
    presets: list[HostedAgentPresetStats] | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        agent = self.agent

        since = self.since.isoformat()

        runs = self.runs

        versions = []
        for versions_item_data in self.versions:
            versions_item = versions_item_data.to_dict()
            versions.append(versions_item)

        tool_runs = self.tool_runs

        tools = []
        for tools_item_data in self.tools:
            tools_item = tools_item_data.to_dict()
            tools.append(tools_item)

        scores: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.scores, Unset):
            scores = []
            for scores_item_data in self.scores:
                scores_item = scores_item_data.to_dict()
                scores.append(scores_item)

        presets: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.presets, Unset):
            presets = []
            for presets_item_data in self.presets:
                presets_item = presets_item_data.to_dict()
                presets.append(presets_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "agent": agent,
                "since": since,
                "runs": runs,
                "versions": versions,
                "tool_runs": tool_runs,
                "tools": tools,
            }
        )
        if scores is not UNSET:
            field_dict["scores"] = scores
        if presets is not UNSET:
            field_dict["presets"] = presets

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.hosted_agent_preset_stats import HostedAgentPresetStats
        from ..models.hosted_agent_score_stats import HostedAgentScoreStats
        from ..models.hosted_agent_tool_stats import HostedAgentToolStats
        from ..models.hosted_agent_version_stats import HostedAgentVersionStats

        d = dict(src_dict)
        agent = d.pop("agent")

        since = datetime.datetime.fromisoformat(d.pop("since"))

        runs = d.pop("runs")

        versions = []
        _versions = d.pop("versions")
        for versions_item_data in _versions:
            versions_item = HostedAgentVersionStats.from_dict(versions_item_data)

            versions.append(versions_item)

        tool_runs = d.pop("tool_runs")

        tools = []
        _tools = d.pop("tools")
        for tools_item_data in _tools:
            tools_item = HostedAgentToolStats.from_dict(tools_item_data)

            tools.append(tools_item)

        _scores = d.pop("scores", UNSET)
        scores: list[HostedAgentScoreStats] | Unset = UNSET
        if _scores is not UNSET:
            scores = []
            for scores_item_data in _scores:
                scores_item = HostedAgentScoreStats.from_dict(scores_item_data)

                scores.append(scores_item)

        _presets = d.pop("presets", UNSET)
        presets: list[HostedAgentPresetStats] | Unset = UNSET
        if _presets is not UNSET:
            presets = []
            for presets_item_data in _presets:
                presets_item = HostedAgentPresetStats.from_dict(presets_item_data)

                presets.append(presets_item)

        hosted_agent_stats = cls(
            agent=agent,
            since=since,
            runs=runs,
            versions=versions,
            tool_runs=tool_runs,
            tools=tools,
            scores=scores,
            presets=presets,
        )

        hosted_agent_stats.additional_properties = d
        return hosted_agent_stats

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
