from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define

from ..types import UNSET, Unset

T = TypeVar("T", bound="DecideWorkflowAgentApprovalBody")


@_attrs_define
class DecideWorkflowAgentApprovalBody:
    approved: bool
    reason: str | Unset = UNSET
    """Shown to the agent with a rejection, at most 1024 UTF-8 bytes."""

    def to_dict(self) -> dict[str, Any]:
        approved = self.approved

        reason = self.reason

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "approved": approved,
            }
        )
        if reason is not UNSET:
            field_dict["reason"] = reason

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        approved = d.pop("approved")

        reason = d.pop("reason", UNSET)

        decide_workflow_agent_approval_body = cls(
            approved=approved,
            reason=reason,
        )

        return decide_workflow_agent_approval_body
