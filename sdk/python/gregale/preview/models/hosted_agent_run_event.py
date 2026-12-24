from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.hosted_agent_run_event_type import HostedAgentRunEventType, check_hosted_agent_run_event_type
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.hosted_agent_run_event_data import HostedAgentRunEventData


T = TypeVar("T", bound="HostedAgentRunEvent")


@_attrs_define
class HostedAgentRunEvent:
    """One entry of a hosted run's timeline."""

    seq: int
    """The event's position, from 1 without gaps."""
    type_: HostedAgentRunEventType
    at: datetime.datetime
    data: HostedAgentRunEventData
    """Metadata of the event; its keys depend on the type."""
    has_content: bool | Unset = UNSET
    """The event's recorded content can be read."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        seq = self.seq

        type_: str = self.type_

        at = self.at.isoformat()

        data = self.data.to_dict()

        has_content = self.has_content

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "seq": seq,
                "type": type_,
                "at": at,
                "data": data,
            }
        )
        if has_content is not UNSET:
            field_dict["has_content"] = has_content

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.hosted_agent_run_event_data import HostedAgentRunEventData

        d = dict(src_dict)
        seq = d.pop("seq")

        type_ = check_hosted_agent_run_event_type(d.pop("type"))

        at = datetime.datetime.fromisoformat(d.pop("at"))

        data = HostedAgentRunEventData.from_dict(d.pop("data"))

        has_content = d.pop("has_content", UNSET)

        hosted_agent_run_event = cls(
            seq=seq,
            type_=type_,
            at=at,
            data=data,
            has_content=has_content,
        )

        hosted_agent_run_event.additional_properties = d
        return hosted_agent_run_event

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
