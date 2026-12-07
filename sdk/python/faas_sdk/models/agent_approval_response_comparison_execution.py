from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.agent_approval_response_comparison_execution_status import (
    AgentApprovalResponseComparisonExecutionStatus,
    check_agent_approval_response_comparison_execution_status,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="AgentApprovalResponseComparisonExecution")


@_attrs_define
class AgentApprovalResponseComparisonExecution:
    """The outcome of a reviewed comparison canary advance approved in the browser."""

    status: AgentApprovalResponseComparisonExecutionStatus
    audit_id: str | Unset = UNSET
    """The retained traffic change audit ID when applied."""
    code: str | Unset = UNSET
    """The problem code when execution is stale or blocked."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        audit_id = self.audit_id

        code = self.code

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
            }
        )
        if audit_id is not UNSET:
            field_dict["audit_id"] = audit_id
        if code is not UNSET:
            field_dict["code"] = code

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        status = check_agent_approval_response_comparison_execution_status(d.pop("status"))

        audit_id = d.pop("audit_id", UNSET)

        code = d.pop("code", UNSET)

        agent_approval_response_comparison_execution = cls(
            status=status,
            audit_id=audit_id,
            code=code,
        )

        agent_approval_response_comparison_execution.additional_properties = d
        return agent_approval_response_comparison_execution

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
