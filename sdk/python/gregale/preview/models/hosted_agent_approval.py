from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.hosted_agent_approval_reason import HostedAgentApprovalReason, check_hosted_agent_approval_reason
from ..models.hosted_agent_approval_state import HostedAgentApprovalState, check_hosted_agent_approval_state
from ..types import UNSET, Unset

T = TypeVar("T", bound="HostedAgentApproval")


@_attrs_define
class HostedAgentApproval:
    """A tool request awaiting or holding a decision."""

    id: UUID
    run_id: UUID
    tool: str
    arguments_sha256: str
    arguments_summary: str
    """Untrusted text supplied by the agent."""
    state: HostedAgentApprovalState
    created_at: datetime.datetime
    expires_at: datetime.datetime
    arguments_incomplete: bool | Unset = UNSET
    """True when the call sends more than arguments_summary shows. Absent otherwise."""
    reason: HostedAgentApprovalReason | Unset = UNSET
    """What holds the call: the tool's mode (policy), outside content (taint), a rule or a limit."""
    detail: str | Unset = UNSET
    """What the rule or limit says. Also names a limit the call passes while it waits for another reason."""
    note: str | Unset = UNSET
    decided_at: datetime.datetime | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        run_id = str(self.run_id)

        tool = self.tool

        arguments_sha256 = self.arguments_sha256

        arguments_summary = self.arguments_summary

        state: str = self.state

        created_at = self.created_at.isoformat()

        expires_at = self.expires_at.isoformat()

        arguments_incomplete = self.arguments_incomplete

        reason: str | Unset = UNSET
        if not isinstance(self.reason, Unset):
            reason = self.reason

        detail = self.detail

        note = self.note

        decided_at: str | Unset = UNSET
        if not isinstance(self.decided_at, Unset):
            decided_at = self.decided_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "run_id": run_id,
                "tool": tool,
                "arguments_sha256": arguments_sha256,
                "arguments_summary": arguments_summary,
                "state": state,
                "created_at": created_at,
                "expires_at": expires_at,
            }
        )
        if arguments_incomplete is not UNSET:
            field_dict["arguments_incomplete"] = arguments_incomplete
        if reason is not UNSET:
            field_dict["reason"] = reason
        if detail is not UNSET:
            field_dict["detail"] = detail
        if note is not UNSET:
            field_dict["note"] = note
        if decided_at is not UNSET:
            field_dict["decided_at"] = decided_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        id = UUID(d.pop("id"))

        run_id = UUID(d.pop("run_id"))

        tool = d.pop("tool")

        arguments_sha256 = d.pop("arguments_sha256")

        arguments_summary = d.pop("arguments_summary")

        state = check_hosted_agent_approval_state(d.pop("state"))

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        expires_at = datetime.datetime.fromisoformat(d.pop("expires_at"))

        arguments_incomplete = d.pop("arguments_incomplete", UNSET)

        _reason = d.pop("reason", UNSET)
        reason: HostedAgentApprovalReason | Unset
        if isinstance(_reason, Unset):
            reason = UNSET
        else:
            reason = check_hosted_agent_approval_reason(_reason)

        detail = d.pop("detail", UNSET)

        note = d.pop("note", UNSET)

        _decided_at = d.pop("decided_at", UNSET)
        decided_at: datetime.datetime | Unset
        if isinstance(_decided_at, Unset):
            decided_at = UNSET
        else:
            decided_at = datetime.datetime.fromisoformat(_decided_at)

        hosted_agent_approval = cls(
            id=id,
            run_id=run_id,
            tool=tool,
            arguments_sha256=arguments_sha256,
            arguments_summary=arguments_summary,
            state=state,
            created_at=created_at,
            expires_at=expires_at,
            arguments_incomplete=arguments_incomplete,
            reason=reason,
            detail=detail,
            note=note,
            decided_at=decided_at,
        )

        hosted_agent_approval.additional_properties = d
        return hosted_agent_approval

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
