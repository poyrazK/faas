from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.managed_postgres_error_history_exact_window import ManagedPostgresErrorHistoryExactWindow
    from ..models.postgres_promotion_timeline_sql_state_counts import PostgresPromotionTimelineSQLStateCounts


T = TypeVar("T", bound="PostgresPromotionTimelineBindingWindow")


@_attrs_define
class PostgresPromotionTimelineBindingWindow:
    """The binding-specific counts recorded in one observation window."""

    counts: PostgresPromotionTimelineSQLStateCounts
    """One SQLSTATE count in the retained PostgreSQL error evidence."""
    follow_up: ManagedPostgresErrorHistoryExactWindow | Unset = UNSET
    """The database, time bounds and optional binding for an exact query error lookback."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        counts = self.counts.to_dict()

        follow_up: dict[str, Any] | Unset = UNSET
        if not isinstance(self.follow_up, Unset):
            follow_up = self.follow_up.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "counts": counts,
            }
        )
        if follow_up is not UNSET:
            field_dict["follow_up"] = follow_up

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.managed_postgres_error_history_exact_window import ManagedPostgresErrorHistoryExactWindow
        from ..models.postgres_promotion_timeline_sql_state_counts import PostgresPromotionTimelineSQLStateCounts

        d = dict(src_dict)
        counts = PostgresPromotionTimelineSQLStateCounts.from_dict(d.pop("counts"))

        _follow_up = d.pop("follow_up", UNSET)
        follow_up: ManagedPostgresErrorHistoryExactWindow | Unset
        if isinstance(_follow_up, Unset):
            follow_up = UNSET
        else:
            follow_up = ManagedPostgresErrorHistoryExactWindow.from_dict(_follow_up)

        postgres_promotion_timeline_binding_window = cls(
            counts=counts,
            follow_up=follow_up,
        )

        postgres_promotion_timeline_binding_window.additional_properties = d
        return postgres_promotion_timeline_binding_window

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
