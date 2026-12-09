from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.production_rollout_history_scope import (
    ProductionRolloutHistoryScope,
    check_production_rollout_history_scope,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.production_rollout_history_entry import ProductionRolloutHistoryEntry
    from ..models.release_traffic_snapshot import ReleaseTrafficSnapshot


T = TypeVar("T", bound="ProductionRolloutHistory")


@_attrs_define
class ProductionRolloutHistory:
    """A page of saved production rollout attempts for an app."""

    app: str
    """App slug whose recorded production rollouts are listed."""
    app_id: UUID
    scope: ProductionRolloutHistoryScope
    items: list[ProductionRolloutHistoryEntry]
    current_traffic: ReleaseTrafficSnapshot | Unset = UNSET
    """The observed production traffic weights for the releases in scope."""
    next_before: str | Unset = UNSET
    """Cursor for the next page of older rollout attempts."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app = self.app

        app_id = str(self.app_id)

        scope: str = self.scope

        items = []
        for items_item_data in self.items:
            items_item = items_item_data.to_dict()
            items.append(items_item)

        current_traffic: dict[str, Any] | Unset = UNSET
        if not isinstance(self.current_traffic, Unset):
            current_traffic = self.current_traffic.to_dict()

        next_before = self.next_before

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app": app,
                "app_id": app_id,
                "scope": scope,
                "items": items,
            }
        )
        if current_traffic is not UNSET:
            field_dict["current_traffic"] = current_traffic
        if next_before is not UNSET:
            field_dict["next_before"] = next_before

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.production_rollout_history_entry import ProductionRolloutHistoryEntry
        from ..models.release_traffic_snapshot import ReleaseTrafficSnapshot

        d = dict(src_dict)
        app = d.pop("app")

        app_id = UUID(d.pop("app_id"))

        scope = check_production_rollout_history_scope(d.pop("scope"))

        items = []
        _items = d.pop("items")
        for items_item_data in _items:
            items_item = ProductionRolloutHistoryEntry.from_dict(items_item_data)

            items.append(items_item)

        _current_traffic = d.pop("current_traffic", UNSET)
        current_traffic: ReleaseTrafficSnapshot | Unset
        if isinstance(_current_traffic, Unset):
            current_traffic = UNSET
        else:
            current_traffic = ReleaseTrafficSnapshot.from_dict(_current_traffic)

        next_before = d.pop("next_before", UNSET)

        production_rollout_history = cls(
            app=app,
            app_id=app_id,
            scope=scope,
            items=items,
            current_traffic=current_traffic,
            next_before=next_before,
        )

        production_rollout_history.additional_properties = d
        return production_rollout_history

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
