from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.release_diff_postgres_change import ReleaseDiffPostgresChange


T = TypeVar("T", bound="ReleaseDiffPostgresBindings")


@_attrs_define
class ReleaseDiffPostgresBindings:
    """Evidence and changes for one kind of managed PostgreSQL binding. Unknown sides are identified separately."""

    from_known: bool
    to_known: bool
    items: list[ReleaseDiffPostgresChange]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        from_known = self.from_known

        to_known = self.to_known

        items = []
        for items_item_data in self.items:
            items_item = items_item_data.to_dict()
            items.append(items_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "from_known": from_known,
                "to_known": to_known,
                "items": items,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_diff_postgres_change import ReleaseDiffPostgresChange

        d = dict(src_dict)
        from_known = d.pop("from_known")

        to_known = d.pop("to_known")

        items = []
        _items = d.pop("items")
        for items_item_data in _items:
            items_item = ReleaseDiffPostgresChange.from_dict(items_item_data)

            items.append(items_item)

        release_diff_postgres_bindings = cls(
            from_known=from_known,
            to_known=to_known,
            items=items,
        )

        release_diff_postgres_bindings.additional_properties = d
        return release_diff_postgres_bindings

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
