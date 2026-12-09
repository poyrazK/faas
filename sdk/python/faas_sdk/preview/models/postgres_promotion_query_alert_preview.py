from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.postgres_promotion_query_alert_preview_baseline_source import (
    PostgresPromotionQueryAlertPreviewBaselineSource,
    check_postgres_promotion_query_alert_preview_baseline_source,
)

if TYPE_CHECKING:
    from ..models.postgres_promotion_query_alert_preview_counts import PostgresPromotionQueryAlertPreviewCounts
    from ..models.postgres_promotion_query_alert_preview_item import PostgresPromotionQueryAlertPreviewItem
    from ..models.postgres_promotion_query_alert_thresholds import PostgresPromotionQueryAlertThresholds


T = TypeVar("T", bound="PostgresPromotionQueryAlertPreview")


@_attrs_define
class PostgresPromotionQueryAlertPreview:
    """How the proposed thresholds would classify retained promotion comparisons."""

    environment_id: UUID
    binding_id: UUID
    database_id: UUID
    from_: datetime.datetime
    until: datetime.datetime
    baseline_source: PostgresPromotionQueryAlertPreviewBaselineSource
    baseline: PostgresPromotionQueryAlertThresholds
    """The latency and execution-time thresholds used to detect a query regression."""
    proposed: PostgresPromotionQueryAlertThresholds
    """The latency and execution-time thresholds used to detect a query regression."""
    counts: PostgresPromotionQueryAlertPreviewCounts
    """Counts of matching, non-matching and inconclusive comparisons in the alert preview."""
    truncated: bool
    """When true, counts and items cover only the newest 100 matching captures."""
    items: list[PostgresPromotionQueryAlertPreviewItem]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        environment_id = str(self.environment_id)

        binding_id = str(self.binding_id)

        database_id = str(self.database_id)

        from_ = self.from_.isoformat()

        until = self.until.isoformat()

        baseline_source: str = self.baseline_source

        baseline = self.baseline.to_dict()

        proposed = self.proposed.to_dict()

        counts = self.counts.to_dict()

        truncated = self.truncated

        items = []
        for items_item_data in self.items:
            items_item = items_item_data.to_dict()
            items.append(items_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "environment_id": environment_id,
                "binding_id": binding_id,
                "database_id": database_id,
                "from": from_,
                "until": until,
                "baseline_source": baseline_source,
                "baseline": baseline,
                "proposed": proposed,
                "counts": counts,
                "truncated": truncated,
                "items": items,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.postgres_promotion_query_alert_preview_counts import PostgresPromotionQueryAlertPreviewCounts
        from ..models.postgres_promotion_query_alert_preview_item import PostgresPromotionQueryAlertPreviewItem
        from ..models.postgres_promotion_query_alert_thresholds import PostgresPromotionQueryAlertThresholds

        d = dict(src_dict)
        environment_id = UUID(d.pop("environment_id"))

        binding_id = UUID(d.pop("binding_id"))

        database_id = UUID(d.pop("database_id"))

        from_ = datetime.datetime.fromisoformat(d.pop("from"))

        until = datetime.datetime.fromisoformat(d.pop("until"))

        baseline_source = check_postgres_promotion_query_alert_preview_baseline_source(d.pop("baseline_source"))

        baseline = PostgresPromotionQueryAlertThresholds.from_dict(d.pop("baseline"))

        proposed = PostgresPromotionQueryAlertThresholds.from_dict(d.pop("proposed"))

        counts = PostgresPromotionQueryAlertPreviewCounts.from_dict(d.pop("counts"))

        truncated = d.pop("truncated")

        items = []
        _items = d.pop("items")
        for items_item_data in _items:
            items_item = PostgresPromotionQueryAlertPreviewItem.from_dict(items_item_data)

            items.append(items_item)

        postgres_promotion_query_alert_preview = cls(
            environment_id=environment_id,
            binding_id=binding_id,
            database_id=database_id,
            from_=from_,
            until=until,
            baseline_source=baseline_source,
            baseline=baseline,
            proposed=proposed,
            counts=counts,
            truncated=truncated,
            items=items,
        )

        postgres_promotion_query_alert_preview.additional_properties = d
        return postgres_promotion_query_alert_preview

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
