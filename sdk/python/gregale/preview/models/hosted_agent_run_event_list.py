from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.hosted_agent_run_event import HostedAgentRunEvent


T = TypeVar("T", bound="HostedAgentRunEventList")


@_attrs_define
class HostedAgentRunEventList:
    """A page of a hosted run's timeline, oldest first."""

    items: list[HostedAgentRunEvent]
    next_after: int
    """The `after` value of the next page."""
    dropped: int
    """Events left out because the timeline was full."""
    finished: bool
    """The run has ended and this page reaches the end of its timeline."""
    content_dropped: int | Unset = UNSET
    """Events kept without their content because a content limit was reached."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        items = []
        for items_item_data in self.items:
            items_item = items_item_data.to_dict()
            items.append(items_item)

        next_after = self.next_after

        dropped = self.dropped

        finished = self.finished

        content_dropped = self.content_dropped

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "items": items,
                "next_after": next_after,
                "dropped": dropped,
                "finished": finished,
            }
        )
        if content_dropped is not UNSET:
            field_dict["content_dropped"] = content_dropped

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.hosted_agent_run_event import HostedAgentRunEvent

        d = dict(src_dict)
        items = []
        _items = d.pop("items")
        for items_item_data in _items:
            items_item = HostedAgentRunEvent.from_dict(items_item_data)

            items.append(items_item)

        next_after = d.pop("next_after")

        dropped = d.pop("dropped")

        finished = d.pop("finished")

        content_dropped = d.pop("content_dropped", UNSET)

        hosted_agent_run_event_list = cls(
            items=items,
            next_after=next_after,
            dropped=dropped,
            finished=finished,
            content_dropped=content_dropped,
        )

        hosted_agent_run_event_list.additional_properties = d
        return hosted_agent_run_event_list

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
