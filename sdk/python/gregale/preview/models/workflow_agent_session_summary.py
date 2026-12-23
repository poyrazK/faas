from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.workflow_agent_session_summary_state import (
    WorkflowAgentSessionSummaryState,
    check_workflow_agent_session_summary_state,
)

T = TypeVar("T", bound="WorkflowAgentSessionSummary")


@_attrs_define
class WorkflowAgentSessionSummary:
    """A session in the history list, without answers."""

    id: UUID
    title: str
    """First 100 characters of the first user message."""
    created_at: datetime.datetime
    state: WorkflowAgentSessionSummaryState
    count: int
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        title = self.title

        created_at = self.created_at.isoformat()

        state: str = self.state

        count = self.count

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "title": title,
                "createdAt": created_at,
                "state": state,
                "count": count,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        id = UUID(d.pop("id"))

        title = d.pop("title")

        created_at = datetime.datetime.fromisoformat(d.pop("createdAt"))

        state = check_workflow_agent_session_summary_state(d.pop("state"))

        count = d.pop("count")

        workflow_agent_session_summary = cls(
            id=id,
            title=title,
            created_at=created_at,
            state=state,
            count=count,
        )

        workflow_agent_session_summary.additional_properties = d
        return workflow_agent_session_summary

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
