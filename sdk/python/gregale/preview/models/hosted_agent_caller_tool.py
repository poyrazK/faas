from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="HostedAgentCallerTool")


@_attrs_define
class HostedAgentCallerTool:
    """A tool your own code runs when the hosted agent calls it."""

    name: str
    description: str
    input_schema: Any | Unset = UNSET
    read_only: bool | Unset = UNSET
    trusted: bool | Unset = UNSET
    mode: str | Unset = UNSET
    timeout_sec: int | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        name = self.name

        description = self.description

        input_schema = self.input_schema

        read_only = self.read_only

        trusted = self.trusted

        mode = self.mode

        timeout_sec = self.timeout_sec

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "name": name,
                "description": description,
            }
        )
        if input_schema is not UNSET:
            field_dict["input_schema"] = input_schema
        if read_only is not UNSET:
            field_dict["read_only"] = read_only
        if trusted is not UNSET:
            field_dict["trusted"] = trusted
        if mode is not UNSET:
            field_dict["mode"] = mode
        if timeout_sec is not UNSET:
            field_dict["timeout_sec"] = timeout_sec

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        name = d.pop("name")

        description = d.pop("description")

        input_schema = d.pop("input_schema", UNSET)

        read_only = d.pop("read_only", UNSET)

        trusted = d.pop("trusted", UNSET)

        mode = d.pop("mode", UNSET)

        timeout_sec = d.pop("timeout_sec", UNSET)

        hosted_agent_caller_tool = cls(
            name=name,
            description=description,
            input_schema=input_schema,
            read_only=read_only,
            trusted=trusted,
            mode=mode,
            timeout_sec=timeout_sec,
        )

        hosted_agent_caller_tool.additional_properties = d
        return hosted_agent_caller_tool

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
