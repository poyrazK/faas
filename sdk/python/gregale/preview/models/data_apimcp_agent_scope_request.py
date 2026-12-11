from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="DataAPIMCPAgentScopeRequest")


@_attrs_define
class DataAPIMCPAgentScopeRequest:
    """One agent connection's scope on a Data API's MCP data tools. A bare name is in the API's first exposed schema and
    matches requests naming no schema; schema.name matches requests naming that schema.

    """

    connection_id: UUID
    """The agent's connection id from gregale mcp connection list."""
    tables: list[str] | Unset = UNSET
    """Tables and views the agent may use."""
    functions: list[str] | Unset = UNSET
    """Functions the agent may call."""
    subject: str | Unset = UNSET
    """JWT subject the agent acts as; absent for the API-wide one."""
    read_only: bool | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        connection_id = str(self.connection_id)

        tables: list[str] | Unset = UNSET
        if not isinstance(self.tables, Unset):
            tables = self.tables

        functions: list[str] | Unset = UNSET
        if not isinstance(self.functions, Unset):
            functions = self.functions

        subject = self.subject

        read_only = self.read_only

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "connection_id": connection_id,
            }
        )
        if tables is not UNSET:
            field_dict["tables"] = tables
        if functions is not UNSET:
            field_dict["functions"] = functions
        if subject is not UNSET:
            field_dict["subject"] = subject
        if read_only is not UNSET:
            field_dict["read_only"] = read_only

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        connection_id = UUID(d.pop("connection_id"))

        tables = cast(list[str], d.pop("tables", UNSET))

        functions = cast(list[str], d.pop("functions", UNSET))

        subject = d.pop("subject", UNSET)

        read_only = d.pop("read_only", UNSET)

        data_apimcp_agent_scope_request = cls(
            connection_id=connection_id,
            tables=tables,
            functions=functions,
            subject=subject,
            read_only=read_only,
        )

        data_apimcp_agent_scope_request.additional_properties = d
        return data_apimcp_agent_scope_request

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
