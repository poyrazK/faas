from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.postgres_promotion_verification_explanation_scope import (
    PostgresPromotionVerificationExplanationScope,
    check_postgres_promotion_verification_explanation_scope,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.postgres_promotion_verification_query import PostgresPromotionVerificationQuery


T = TypeVar("T", bound="PostgresPromotionVerificationExplanation")


@_attrs_define
class PostgresPromotionVerificationExplanation:
    """A reason and any threshold that contributed to the release verification verdict."""

    scope: PostgresPromotionVerificationExplanationScope
    before_coverage_percent: float
    after_coverage_percent: float
    matching_query_count: int
    """Number of queries in the saved comparison that met both thresholds."""
    queries: list[PostgresPromotionVerificationQuery]
    """Highest added execution time per minute first. Every row met both thresholds."""
    largest_added_execution_ms_per_minute: float | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        scope: str = self.scope

        before_coverage_percent = self.before_coverage_percent

        after_coverage_percent = self.after_coverage_percent

        matching_query_count = self.matching_query_count

        queries = []
        for queries_item_data in self.queries:
            queries_item = queries_item_data.to_dict()
            queries.append(queries_item)

        largest_added_execution_ms_per_minute = self.largest_added_execution_ms_per_minute

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "scope": scope,
                "before_coverage_percent": before_coverage_percent,
                "after_coverage_percent": after_coverage_percent,
                "matching_query_count": matching_query_count,
                "queries": queries,
            }
        )
        if largest_added_execution_ms_per_minute is not UNSET:
            field_dict["largest_added_execution_ms_per_minute"] = largest_added_execution_ms_per_minute

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.postgres_promotion_verification_query import PostgresPromotionVerificationQuery

        d = dict(src_dict)
        scope = check_postgres_promotion_verification_explanation_scope(d.pop("scope"))

        before_coverage_percent = d.pop("before_coverage_percent")

        after_coverage_percent = d.pop("after_coverage_percent")

        matching_query_count = d.pop("matching_query_count")

        queries = []
        _queries = d.pop("queries")
        for queries_item_data in _queries:
            queries_item = PostgresPromotionVerificationQuery.from_dict(queries_item_data)

            queries.append(queries_item)

        largest_added_execution_ms_per_minute = d.pop("largest_added_execution_ms_per_minute", UNSET)

        postgres_promotion_verification_explanation = cls(
            scope=scope,
            before_coverage_percent=before_coverage_percent,
            after_coverage_percent=after_coverage_percent,
            matching_query_count=matching_query_count,
            queries=queries,
            largest_added_execution_ms_per_minute=largest_added_execution_ms_per_minute,
        )

        postgres_promotion_verification_explanation.additional_properties = d
        return postgres_promotion_verification_explanation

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
