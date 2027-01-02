from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="HostedAgentRunFailureGroup")


@_attrs_define
class HostedAgentRunFailureGroup:
    """Failed runs that ended the same way, with the newest run IDs."""

    id: str
    status: str
    state: str
    runs: int
    tenants: int
    first_seen_at: datetime.datetime
    last_seen_at: datetime.datetime
    first_version: int
    last_version: int
    run_ids: list[str]
    outcome_code: str | Unset = UNSET
    message: str | Unset = UNSET
    exit_code: int | Unset = UNSET
    tool: str | Unset = UNSET
    tool_status: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = self.id

        status = self.status

        state = self.state

        runs = self.runs

        tenants = self.tenants

        first_seen_at = self.first_seen_at.isoformat()

        last_seen_at = self.last_seen_at.isoformat()

        first_version = self.first_version

        last_version = self.last_version

        run_ids = self.run_ids

        outcome_code = self.outcome_code

        message = self.message

        exit_code = self.exit_code

        tool = self.tool

        tool_status = self.tool_status

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "status": status,
                "state": state,
                "runs": runs,
                "tenants": tenants,
                "first_seen_at": first_seen_at,
                "last_seen_at": last_seen_at,
                "first_version": first_version,
                "last_version": last_version,
                "run_ids": run_ids,
            }
        )
        if outcome_code is not UNSET:
            field_dict["outcome_code"] = outcome_code
        if message is not UNSET:
            field_dict["message"] = message
        if exit_code is not UNSET:
            field_dict["exit_code"] = exit_code
        if tool is not UNSET:
            field_dict["tool"] = tool
        if tool_status is not UNSET:
            field_dict["tool_status"] = tool_status

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        id = d.pop("id")

        status = d.pop("status")

        state = d.pop("state")

        runs = d.pop("runs")

        tenants = d.pop("tenants")

        first_seen_at = datetime.datetime.fromisoformat(d.pop("first_seen_at"))

        last_seen_at = datetime.datetime.fromisoformat(d.pop("last_seen_at"))

        first_version = d.pop("first_version")

        last_version = d.pop("last_version")

        run_ids = cast(list[str], d.pop("run_ids"))

        outcome_code = d.pop("outcome_code", UNSET)

        message = d.pop("message", UNSET)

        exit_code = d.pop("exit_code", UNSET)

        tool = d.pop("tool", UNSET)

        tool_status = d.pop("tool_status", UNSET)

        hosted_agent_run_failure_group = cls(
            id=id,
            status=status,
            state=state,
            runs=runs,
            tenants=tenants,
            first_seen_at=first_seen_at,
            last_seen_at=last_seen_at,
            first_version=first_version,
            last_version=last_version,
            run_ids=run_ids,
            outcome_code=outcome_code,
            message=message,
            exit_code=exit_code,
            tool=tool,
            tool_status=tool_status,
        )

        hosted_agent_run_failure_group.additional_properties = d
        return hosted_agent_run_failure_group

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
