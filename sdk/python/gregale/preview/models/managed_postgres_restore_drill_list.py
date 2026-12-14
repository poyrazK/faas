from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.managed_postgres_restore_drill_run import ManagedPostgresRestoreDrillRun


T = TypeVar("T", bound="ManagedPostgresRestoreDrillList")


@_attrs_define
class ManagedPostgresRestoreDrillList:
    """A page of restore drill attempts ordered by creation time and run ID descending."""

    source_database_id: UUID
    items: list[ManagedPostgresRestoreDrillRun]
    next_cursor: UUID | Unset = UNSET
    """Use this value to continue when more attempts are available."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        source_database_id = str(self.source_database_id)

        items = []
        for items_item_data in self.items:
            items_item = items_item_data.to_dict()
            items.append(items_item)

        next_cursor: str | Unset = UNSET
        if not isinstance(self.next_cursor, Unset):
            next_cursor = str(self.next_cursor)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "source_database_id": source_database_id,
                "items": items,
            }
        )
        if next_cursor is not UNSET:
            field_dict["next_cursor"] = next_cursor

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.managed_postgres_restore_drill_run import ManagedPostgresRestoreDrillRun

        d = dict(src_dict)
        source_database_id = UUID(d.pop("source_database_id"))

        items = []
        _items = d.pop("items")
        for items_item_data in _items:
            items_item = ManagedPostgresRestoreDrillRun.from_dict(items_item_data)

            items.append(items_item)

        _next_cursor = d.pop("next_cursor", UNSET)
        next_cursor: UUID | Unset
        if isinstance(_next_cursor, Unset):
            next_cursor = UNSET
        else:
            next_cursor = UUID(_next_cursor)

        managed_postgres_restore_drill_list = cls(
            source_database_id=source_database_id,
            items=items,
            next_cursor=next_cursor,
        )

        managed_postgres_restore_drill_list.additional_properties = d
        return managed_postgres_restore_drill_list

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
