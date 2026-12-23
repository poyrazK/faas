from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="GetWorkflowAgentApprovalResponse200")


@_attrs_define
class GetWorkflowAgentApprovalResponse200:
    approval_id: str
    run_id: UUID
    tool: str
    input_: Any
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        approval_id = self.approval_id

        run_id = str(self.run_id)

        tool = self.tool

        input_ = self.input_

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "approvalId": approval_id,
                "runId": run_id,
                "tool": tool,
                "input": input_,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        approval_id = d.pop("approvalId")

        run_id = UUID(d.pop("runId"))

        tool = d.pop("tool")

        input_ = d.pop("input")

        get_workflow_agent_approval_response_200 = cls(
            approval_id=approval_id,
            run_id=run_id,
            tool=tool,
            input_=input_,
        )

        get_workflow_agent_approval_response_200.additional_properties = d
        return get_workflow_agent_approval_response_200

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
