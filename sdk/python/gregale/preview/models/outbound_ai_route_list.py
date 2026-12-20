from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.outbound_ai_route import OutboundAIRoute


T = TypeVar("T", bound="OutboundAIRouteList")


@_attrs_define
class OutboundAIRouteList:
    """The account's AI routes."""

    items: list[OutboundAIRoute]
    comparison_enabled: bool | Unset = UNSET
    task_rollouts_enabled: bool | Unset = UNSET
    task_outcomes_enabled: bool | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        items = []
        for items_item_data in self.items:
            items_item = items_item_data.to_dict()
            items.append(items_item)

        comparison_enabled = self.comparison_enabled

        task_rollouts_enabled = self.task_rollouts_enabled

        task_outcomes_enabled = self.task_outcomes_enabled

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "items": items,
            }
        )
        if comparison_enabled is not UNSET:
            field_dict["comparison_enabled"] = comparison_enabled
        if task_rollouts_enabled is not UNSET:
            field_dict["task_rollouts_enabled"] = task_rollouts_enabled
        if task_outcomes_enabled is not UNSET:
            field_dict["task_outcomes_enabled"] = task_outcomes_enabled

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.outbound_ai_route import OutboundAIRoute

        d = dict(src_dict)
        items = []
        _items = d.pop("items")
        for items_item_data in _items:
            items_item = OutboundAIRoute.from_dict(items_item_data)

            items.append(items_item)

        comparison_enabled = d.pop("comparison_enabled", UNSET)

        task_rollouts_enabled = d.pop("task_rollouts_enabled", UNSET)

        task_outcomes_enabled = d.pop("task_outcomes_enabled", UNSET)

        outbound_ai_route_list = cls(
            items=items,
            comparison_enabled=comparison_enabled,
            task_rollouts_enabled=task_rollouts_enabled,
            task_outcomes_enabled=task_outcomes_enabled,
        )

        outbound_ai_route_list.additional_properties = d
        return outbound_ai_route_list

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
