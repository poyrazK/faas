from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.account_trace_agent_run_relation import (
    AccountTraceAgentRunRelation,
    check_account_trace_agent_run_relation,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="AccountTraceAgentRun")


@_attrs_define
class AccountTraceAgentRun:
    """A hosted agent run that belongs to a trace."""

    id: UUID
    agent: str
    agent_version: int
    state: str
    relation: AccountTraceAgentRunRelation
    """`own`: the trace is the run's, and its requests were made by the run's tools. `started`: a request of the
    trace started the run."""
    queued_at: datetime.datetime
    finished_at: datetime.datetime | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        agent = self.agent

        agent_version = self.agent_version

        state = self.state

        relation: str = self.relation

        queued_at = self.queued_at.isoformat()

        finished_at: str | Unset = UNSET
        if not isinstance(self.finished_at, Unset):
            finished_at = self.finished_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "agent": agent,
                "agent_version": agent_version,
                "state": state,
                "relation": relation,
                "queued_at": queued_at,
            }
        )
        if finished_at is not UNSET:
            field_dict["finished_at"] = finished_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        id = UUID(d.pop("id"))

        agent = d.pop("agent")

        agent_version = d.pop("agent_version")

        state = d.pop("state")

        relation = check_account_trace_agent_run_relation(d.pop("relation"))

        queued_at = datetime.datetime.fromisoformat(d.pop("queued_at"))

        _finished_at = d.pop("finished_at", UNSET)
        finished_at: datetime.datetime | Unset
        if isinstance(_finished_at, Unset):
            finished_at = UNSET
        else:
            finished_at = datetime.datetime.fromisoformat(_finished_at)

        account_trace_agent_run = cls(
            id=id,
            agent=agent,
            agent_version=agent_version,
            state=state,
            relation=relation,
            queued_at=queued_at,
            finished_at=finished_at,
        )

        account_trace_agent_run.additional_properties = d
        return account_trace_agent_run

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
