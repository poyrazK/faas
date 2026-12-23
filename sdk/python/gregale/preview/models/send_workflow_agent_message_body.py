from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define

T = TypeVar("T", bound="SendWorkflowAgentMessageBody")


@_attrs_define
class SendWorkflowAgentMessageBody:
    message: str
    """Maximum 4096 UTF-8 bytes."""

    def to_dict(self) -> dict[str, Any]:
        message = self.message

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "message": message,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        message = d.pop("message")

        send_workflow_agent_message_body = cls(
            message=message,
        )

        return send_workflow_agent_message_body
