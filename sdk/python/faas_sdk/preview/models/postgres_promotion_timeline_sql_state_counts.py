from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="PostgresPromotionTimelineSQLStateCounts")


@_attrs_define
class PostgresPromotionTimelineSQLStateCounts:
    """One SQLSTATE count in the retained PostgreSQL error evidence."""

    deadlock: int
    """Deadlock detected (SQLSTATE 40P01)."""
    lock_not_available: int
    """Lock unavailable (SQLSTATE 55P03)."""
    query_canceled: int
    """Query canceled (SQLSTATE 57014)."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        deadlock = self.deadlock

        lock_not_available = self.lock_not_available

        query_canceled = self.query_canceled

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "deadlock": deadlock,
                "lock_not_available": lock_not_available,
                "query_canceled": query_canceled,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        deadlock = d.pop("deadlock")

        lock_not_available = d.pop("lock_not_available")

        query_canceled = d.pop("query_canceled")

        postgres_promotion_timeline_sql_state_counts = cls(
            deadlock=deadlock,
            lock_not_available=lock_not_available,
            query_canceled=query_canceled,
        )

        postgres_promotion_timeline_sql_state_counts.additional_properties = d
        return postgres_promotion_timeline_sql_state_counts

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
