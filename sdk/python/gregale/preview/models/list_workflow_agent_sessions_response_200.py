from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.workflow_agent_session_summary import WorkflowAgentSessionSummary


T = TypeVar("T", bound="ListWorkflowAgentSessionsResponse200")


@_attrs_define
class ListWorkflowAgentSessionsResponse200:
    items: list[WorkflowAgentSessionSummary]
    next_: UUID | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        items = []
        for items_item_data in self.items:
            items_item = items_item_data.to_dict()
            items.append(items_item)

        next_: str | Unset = UNSET
        if not isinstance(self.next_, Unset):
            next_ = str(self.next_)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "items": items,
            }
        )
        if next_ is not UNSET:
            field_dict["next"] = next_

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.workflow_agent_session_summary import WorkflowAgentSessionSummary

        d = dict(src_dict)
        items = []
        _items = d.pop("items")
        for items_item_data in _items:
            items_item = WorkflowAgentSessionSummary.from_dict(items_item_data)

            items.append(items_item)

        _next_ = d.pop("next", UNSET)
        next_: UUID | Unset
        if isinstance(_next_, Unset):
            next_ = UNSET
        else:
            next_ = UUID(_next_)

        list_workflow_agent_sessions_response_200 = cls(
            items=items,
            next_=next_,
        )

        list_workflow_agent_sessions_response_200.additional_properties = d
        return list_workflow_agent_sessions_response_200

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
