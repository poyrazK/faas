from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.hosted_agent_run_fanout_member_role import (
    HostedAgentRunFanoutMemberRole,
    check_hosted_agent_run_fanout_member_role,
)

T = TypeVar("T", bound="HostedAgentRunFanoutMember")


@_attrs_define
class HostedAgentRunFanoutMember:
    """Set on a run that another run started as part of its fan-out."""

    run_id: UUID
    role: HostedAgentRunFanoutMemberRole
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        run_id = str(self.run_id)

        role: str = self.role

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "run_id": run_id,
                "role": role,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        run_id = UUID(d.pop("run_id"))

        role = check_hosted_agent_run_fanout_member_role(d.pop("role"))

        hosted_agent_run_fanout_member = cls(
            run_id=run_id,
            role=role,
        )

        hosted_agent_run_fanout_member.additional_properties = d
        return hosted_agent_run_fanout_member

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
