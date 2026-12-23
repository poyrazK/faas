from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="WorkflowAgentTurn")


@_attrs_define
class WorkflowAgentTurn:
    """One message and the workflow run that answers it."""

    run_id: UUID
    message: str
    status: str
    retry_of: UUID | Unset = UNSET
    text: str | Unset = UNSET
    stop_reason: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        run_id = str(self.run_id)

        message = self.message

        status = self.status

        retry_of: str | Unset = UNSET
        if not isinstance(self.retry_of, Unset):
            retry_of = str(self.retry_of)

        text = self.text

        stop_reason = self.stop_reason

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "runId": run_id,
                "message": message,
                "status": status,
            }
        )
        if retry_of is not UNSET:
            field_dict["retryOf"] = retry_of
        if text is not UNSET:
            field_dict["text"] = text
        if stop_reason is not UNSET:
            field_dict["stopReason"] = stop_reason

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        run_id = UUID(d.pop("runId"))

        message = d.pop("message")

        status = d.pop("status")

        _retry_of = d.pop("retryOf", UNSET)
        retry_of: UUID | Unset
        if isinstance(_retry_of, Unset):
            retry_of = UNSET
        else:
            retry_of = UUID(_retry_of)

        text = d.pop("text", UNSET)

        stop_reason = d.pop("stopReason", UNSET)

        workflow_agent_turn = cls(
            run_id=run_id,
            message=message,
            status=status,
            retry_of=retry_of,
            text=text,
            stop_reason=stop_reason,
        )

        workflow_agent_turn.additional_properties = d
        return workflow_agent_turn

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
