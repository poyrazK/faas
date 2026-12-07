from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.postgres_promotion_timeline_query_errors import PostgresPromotionTimelineQueryErrors
    from ..models.postgres_promotion_timeline_source import PostgresPromotionTimelineSource


T = TypeVar("T", bound="PostgresPromotionTimelineSources")


@_attrs_define
class PostgresPromotionTimelineSources:
    """The query and error evidence sources available for a promotion timeline."""

    promotion: PostgresPromotionTimelineSource
    """The status and scope of one PostgreSQL timeline evidence source."""
    comparison: PostgresPromotionTimelineSource
    """The status and scope of one PostgreSQL timeline evidence source."""
    compute_activity: PostgresPromotionTimelineSource
    """The status and scope of one PostgreSQL timeline evidence source."""
    query_errors: PostgresPromotionTimelineQueryErrors
    """Query error counts and breakdowns observed in the promotion windows."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        promotion = self.promotion.to_dict()

        comparison = self.comparison.to_dict()

        compute_activity = self.compute_activity.to_dict()

        query_errors = self.query_errors.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "promotion": promotion,
                "comparison": comparison,
                "compute_activity": compute_activity,
                "query_errors": query_errors,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.postgres_promotion_timeline_query_errors import PostgresPromotionTimelineQueryErrors
        from ..models.postgres_promotion_timeline_source import PostgresPromotionTimelineSource

        d = dict(src_dict)
        promotion = PostgresPromotionTimelineSource.from_dict(d.pop("promotion"))

        comparison = PostgresPromotionTimelineSource.from_dict(d.pop("comparison"))

        compute_activity = PostgresPromotionTimelineSource.from_dict(d.pop("compute_activity"))

        query_errors = PostgresPromotionTimelineQueryErrors.from_dict(d.pop("query_errors"))

        postgres_promotion_timeline_sources = cls(
            promotion=promotion,
            comparison=comparison,
            compute_activity=compute_activity,
            query_errors=query_errors,
        )

        postgres_promotion_timeline_sources.additional_properties = d
        return postgres_promotion_timeline_sources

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
