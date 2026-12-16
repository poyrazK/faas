from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.postgres_promotion_timeline_binding_breakdown import PostgresPromotionTimelineBindingBreakdown
    from ..models.postgres_promotion_timeline_error_window import PostgresPromotionTimelineErrorWindow


T = TypeVar("T", bound="PostgresPromotionTimelineQueryErrors")


@_attrs_define
class PostgresPromotionTimelineQueryErrors:
    """Query error counts and breakdowns observed in the promotion windows."""

    before: PostgresPromotionTimelineErrorWindow
    """The observed PostgreSQL query errors for one comparison window."""
    after: PostgresPromotionTimelineErrorWindow
    """The observed PostgreSQL query errors for one comparison window."""
    by_binding: PostgresPromotionTimelineBindingBreakdown | Unset = UNSET
    """Recorded query errors grouped by binding for a promotion comparison."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        before = self.before.to_dict()

        after = self.after.to_dict()

        by_binding: dict[str, Any] | Unset = UNSET
        if not isinstance(self.by_binding, Unset):
            by_binding = self.by_binding.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "before": before,
                "after": after,
            }
        )
        if by_binding is not UNSET:
            field_dict["by_binding"] = by_binding

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.postgres_promotion_timeline_binding_breakdown import PostgresPromotionTimelineBindingBreakdown
        from ..models.postgres_promotion_timeline_error_window import PostgresPromotionTimelineErrorWindow

        d = dict(src_dict)
        before = PostgresPromotionTimelineErrorWindow.from_dict(d.pop("before"))

        after = PostgresPromotionTimelineErrorWindow.from_dict(d.pop("after"))

        _by_binding = d.pop("by_binding", UNSET)
        by_binding: PostgresPromotionTimelineBindingBreakdown | Unset
        if isinstance(_by_binding, Unset):
            by_binding = UNSET
        else:
            by_binding = PostgresPromotionTimelineBindingBreakdown.from_dict(_by_binding)

        postgres_promotion_timeline_query_errors = cls(
            before=before,
            after=after,
            by_binding=by_binding,
        )

        postgres_promotion_timeline_query_errors.additional_properties = d
        return postgres_promotion_timeline_query_errors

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
