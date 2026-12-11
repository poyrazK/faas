from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.managed_postgres_recovery_item import ManagedPostgresRecoveryItem


T = TypeVar("T", bound="ManagedPostgresRecoveryReport")


@_attrs_define
class ManagedPostgresRecoveryReport:
    """Recovery verdicts for the databases visible in the selected workspace."""

    evaluated_at: datetime.datetime
    max_age_seconds: float
    needs_attention_count: int
    items: list[ManagedPostgresRecoveryItem]
    """Databases needing attention first, then sorted by name and ID within each group."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        evaluated_at = self.evaluated_at.isoformat()

        max_age_seconds = self.max_age_seconds

        needs_attention_count = self.needs_attention_count

        items = []
        for items_item_data in self.items:
            items_item = items_item_data.to_dict()
            items.append(items_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "evaluated_at": evaluated_at,
                "max_age_seconds": max_age_seconds,
                "needs_attention_count": needs_attention_count,
                "items": items,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.managed_postgres_recovery_item import ManagedPostgresRecoveryItem

        d = dict(src_dict)
        evaluated_at = datetime.datetime.fromisoformat(d.pop("evaluated_at"))

        max_age_seconds = d.pop("max_age_seconds")

        needs_attention_count = d.pop("needs_attention_count")

        items = []
        _items = d.pop("items")
        for items_item_data in _items:
            items_item = ManagedPostgresRecoveryItem.from_dict(items_item_data)

            items.append(items_item)

        managed_postgres_recovery_report = cls(
            evaluated_at=evaluated_at,
            max_age_seconds=max_age_seconds,
            needs_attention_count=needs_attention_count,
            items=items,
        )

        managed_postgres_recovery_report.additional_properties = d
        return managed_postgres_recovery_report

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
