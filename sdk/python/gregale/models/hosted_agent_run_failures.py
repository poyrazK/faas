from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.hosted_agent_run_failure_group import HostedAgentRunFailureGroup


T = TypeVar("T", bound="HostedAgentRunFailures")


@_attrs_define
class HostedAgentRunFailures:
    """A hosted agent's failed runs of recent days, grouped by how they failed."""

    agent: str
    days: int
    finished_runs: int
    failed_runs: int
    grouped_runs: int
    groups: list[HostedAgentRunFailureGroup]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        agent = self.agent

        days = self.days

        finished_runs = self.finished_runs

        failed_runs = self.failed_runs

        grouped_runs = self.grouped_runs

        groups = []
        for groups_item_data in self.groups:
            groups_item = groups_item_data.to_dict()
            groups.append(groups_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "agent": agent,
                "days": days,
                "finished_runs": finished_runs,
                "failed_runs": failed_runs,
                "grouped_runs": grouped_runs,
                "groups": groups,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.hosted_agent_run_failure_group import HostedAgentRunFailureGroup

        d = dict(src_dict)
        agent = d.pop("agent")

        days = d.pop("days")

        finished_runs = d.pop("finished_runs")

        failed_runs = d.pop("failed_runs")

        grouped_runs = d.pop("grouped_runs")

        groups = []
        _groups = d.pop("groups")
        for groups_item_data in _groups:
            groups_item = HostedAgentRunFailureGroup.from_dict(groups_item_data)

            groups.append(groups_item)

        hosted_agent_run_failures = cls(
            agent=agent,
            days=days,
            finished_runs=finished_runs,
            failed_runs=failed_runs,
            grouped_runs=grouped_runs,
            groups=groups,
        )

        hosted_agent_run_failures.additional_properties = d
        return hosted_agent_run_failures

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
