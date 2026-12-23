from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="ManagedPostgresRestoreDrillCheckChanges")


@_attrs_define
class ManagedPostgresRestoreDrillCheckChanges:
    """Check names and relative order changes, without input key values."""

    added: list[str]
    removed: list[str]
    modified: list[str]
    order_changed: bool
    """The relative order of retained checks changed."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        added = self.added

        removed = self.removed

        modified = self.modified

        order_changed = self.order_changed

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "added": added,
                "removed": removed,
                "modified": modified,
                "order_changed": order_changed,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        added = cast(list[str], d.pop("added"))

        removed = cast(list[str], d.pop("removed"))

        modified = cast(list[str], d.pop("modified"))

        order_changed = d.pop("order_changed")

        managed_postgres_restore_drill_check_changes = cls(
            added=added,
            removed=removed,
            modified=modified,
            order_changed=order_changed,
        )

        managed_postgres_restore_drill_check_changes.additional_properties = d
        return managed_postgres_restore_drill_check_changes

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
