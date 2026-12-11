from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="DataAPIMCPAgentScope")


@_attrs_define
class DataAPIMCPAgentScope:
    """A stored agent scope."""

    name: str
    connection_id: UUID
    connection_live: bool
    """Whether a live connection has this id."""
    tables: list[str]
    functions: list[str]
    created_at: datetime.datetime
    updated_at: datetime.datetime
    subject: str | Unset = UNSET
    read_only: bool | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        name = self.name

        connection_id = str(self.connection_id)

        connection_live = self.connection_live

        tables = self.tables

        functions = self.functions

        created_at = self.created_at.isoformat()

        updated_at = self.updated_at.isoformat()

        subject = self.subject

        read_only = self.read_only

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "name": name,
                "connection_id": connection_id,
                "connection_live": connection_live,
                "tables": tables,
                "functions": functions,
                "created_at": created_at,
                "updated_at": updated_at,
            }
        )
        if subject is not UNSET:
            field_dict["subject"] = subject
        if read_only is not UNSET:
            field_dict["read_only"] = read_only

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        name = d.pop("name")

        connection_id = UUID(d.pop("connection_id"))

        connection_live = d.pop("connection_live")

        tables = cast(list[str], d.pop("tables"))

        functions = cast(list[str], d.pop("functions"))

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        updated_at = datetime.datetime.fromisoformat(d.pop("updated_at"))

        subject = d.pop("subject", UNSET)

        read_only = d.pop("read_only", UNSET)

        data_apimcp_agent_scope = cls(
            name=name,
            connection_id=connection_id,
            connection_live=connection_live,
            tables=tables,
            functions=functions,
            created_at=created_at,
            updated_at=updated_at,
            subject=subject,
            read_only=read_only,
        )

        data_apimcp_agent_scope.additional_properties = d
        return data_apimcp_agent_scope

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
