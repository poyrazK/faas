from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="HostedAgentRunEventContent")


@_attrs_define
class HostedAgentRunEventContent:
    """What one event of a hosted run read and wrote, redacted. A missing side was not recorded."""

    seq: int
    type_: str
    """The event's type."""
    expires_at: datetime.datetime
    """When the content is deleted."""
    input_: str | Unset = UNSET
    """A tool's arguments, or the messages a model call added."""
    input_truncated: bool | Unset = UNSET
    output: str | Unset = UNSET
    """A tool's result, a model's answer, or the text the harness printed."""
    output_truncated: bool | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        seq = self.seq

        type_ = self.type_

        expires_at = self.expires_at.isoformat()

        input_ = self.input_

        input_truncated = self.input_truncated

        output = self.output

        output_truncated = self.output_truncated

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "seq": seq,
                "type": type_,
                "expires_at": expires_at,
            }
        )
        if input_ is not UNSET:
            field_dict["input"] = input_
        if input_truncated is not UNSET:
            field_dict["input_truncated"] = input_truncated
        if output is not UNSET:
            field_dict["output"] = output
        if output_truncated is not UNSET:
            field_dict["output_truncated"] = output_truncated

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        seq = d.pop("seq")

        type_ = d.pop("type")

        expires_at = datetime.datetime.fromisoformat(d.pop("expires_at"))

        input_ = d.pop("input", UNSET)

        input_truncated = d.pop("input_truncated", UNSET)

        output = d.pop("output", UNSET)

        output_truncated = d.pop("output_truncated", UNSET)

        hosted_agent_run_event_content = cls(
            seq=seq,
            type_=type_,
            expires_at=expires_at,
            input_=input_,
            input_truncated=input_truncated,
            output=output,
            output_truncated=output_truncated,
        )

        hosted_agent_run_event_content.additional_properties = d
        return hosted_agent_run_event_content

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
