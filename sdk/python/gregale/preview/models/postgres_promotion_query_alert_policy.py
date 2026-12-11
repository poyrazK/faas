from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="PostgresPromotionQueryAlertPolicy")


@_attrs_define
class PostgresPromotionQueryAlertPolicy:
    """The retained receiver and regression thresholds for PostgreSQL promotion alerts."""

    webhook_id: UUID
    min_latency_increase_percent: int
    min_added_execution_ms_per_minute: int
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        webhook_id = str(self.webhook_id)

        min_latency_increase_percent = self.min_latency_increase_percent

        min_added_execution_ms_per_minute = self.min_added_execution_ms_per_minute

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "webhook_id": webhook_id,
                "min_latency_increase_percent": min_latency_increase_percent,
                "min_added_execution_ms_per_minute": min_added_execution_ms_per_minute,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        webhook_id = UUID(d.pop("webhook_id"))

        min_latency_increase_percent = d.pop("min_latency_increase_percent")

        min_added_execution_ms_per_minute = d.pop("min_added_execution_ms_per_minute")

        postgres_promotion_query_alert_policy = cls(
            webhook_id=webhook_id,
            min_latency_increase_percent=min_latency_increase_percent,
            min_added_execution_ms_per_minute=min_added_execution_ms_per_minute,
        )

        postgres_promotion_query_alert_policy.additional_properties = d
        return postgres_promotion_query_alert_policy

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
