from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define

T = TypeVar("T", bound="AgentMCPOAuthBinding")


@_attrs_define
class AgentMCPOAuthBinding:
    """Immutable delegation of a guided OAuth connection and its allowed tools to one hosted agent inbox."""

    endpoint_id: UUID
    binding_sha256: str
    tools: list[str]

    def to_dict(self) -> dict[str, Any]:
        endpoint_id = str(self.endpoint_id)

        binding_sha256 = self.binding_sha256

        tools = self.tools

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "endpoint_id": endpoint_id,
                "binding_sha256": binding_sha256,
                "tools": tools,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        endpoint_id = UUID(d.pop("endpoint_id"))

        binding_sha256 = d.pop("binding_sha256")

        tools = cast(list[str], d.pop("tools"))

        agent_mcpo_auth_binding = cls(
            endpoint_id=endpoint_id,
            binding_sha256=binding_sha256,
            tools=tools,
        )

        return agent_mcpo_auth_binding
