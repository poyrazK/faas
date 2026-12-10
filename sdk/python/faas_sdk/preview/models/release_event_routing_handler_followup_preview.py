from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_event_routing_handler_followup_preview_item import (
        ReleaseEventRoutingHandlerFollowupPreviewItem,
    )


T = TypeVar("T", bound="ReleaseEventRoutingHandlerFollowupPreview")


@_attrs_define
class ReleaseEventRoutingHandlerFollowupPreview:
    """Eligible follow-up handler replays after a newer release restored a tested route."""

    items: list[ReleaseEventRoutingHandlerFollowupPreviewItem]
    target_window_id: UUID | Unset = UNSET
    """Serving release window to confirm."""
    target_deployment_id: UUID | Unset = UNSET
    """Subscriber deployment that would run the follow-up."""
    can_confirm: bool | Unset = UNSET
    """Present and true when the caller can confirm eligible items."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        items = []
        for items_item_data in self.items:
            items_item = items_item_data.to_dict()
            items.append(items_item)

        target_window_id: str | Unset = UNSET
        if not isinstance(self.target_window_id, Unset):
            target_window_id = str(self.target_window_id)

        target_deployment_id: str | Unset = UNSET
        if not isinstance(self.target_deployment_id, Unset):
            target_deployment_id = str(self.target_deployment_id)

        can_confirm = self.can_confirm

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "items": items,
            }
        )
        if target_window_id is not UNSET:
            field_dict["target_window_id"] = target_window_id
        if target_deployment_id is not UNSET:
            field_dict["target_deployment_id"] = target_deployment_id
        if can_confirm is not UNSET:
            field_dict["can_confirm"] = can_confirm

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_event_routing_handler_followup_preview_item import (
            ReleaseEventRoutingHandlerFollowupPreviewItem,
        )

        d = dict(src_dict)
        items = []
        _items = d.pop("items")
        for items_item_data in _items:
            items_item = ReleaseEventRoutingHandlerFollowupPreviewItem.from_dict(items_item_data)

            items.append(items_item)

        _target_window_id = d.pop("target_window_id", UNSET)
        target_window_id: UUID | Unset
        if isinstance(_target_window_id, Unset):
            target_window_id = UNSET
        else:
            target_window_id = UUID(_target_window_id)

        _target_deployment_id = d.pop("target_deployment_id", UNSET)
        target_deployment_id: UUID | Unset
        if isinstance(_target_deployment_id, Unset):
            target_deployment_id = UNSET
        else:
            target_deployment_id = UUID(_target_deployment_id)

        can_confirm = d.pop("can_confirm", UNSET)

        release_event_routing_handler_followup_preview = cls(
            items=items,
            target_window_id=target_window_id,
            target_deployment_id=target_deployment_id,
            can_confirm=can_confirm,
        )

        release_event_routing_handler_followup_preview.additional_properties = d
        return release_event_routing_handler_followup_preview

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
