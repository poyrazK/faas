from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="SetPostgresPromotionQueryAlertRequest")


@_attrs_define
class SetPostgresPromotionQueryAlertRequest:
    """Select a regression receiver and the thresholds that qualify a query alert."""

    webhook_id: str
    """An enabled JSON or CloudEvents webhook UUID on the binding app, or an empty string to disable notifications."""
    min_latency_increase_percent: int | Unset = UNSET
    """Defaults to 30 when opting in."""
    min_added_execution_ms_per_minute: int | Unset = UNSET
    """Defaults to 1000 when opting in."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        webhook_id = self.webhook_id

        min_latency_increase_percent = self.min_latency_increase_percent

        min_added_execution_ms_per_minute = self.min_added_execution_ms_per_minute

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "webhook_id": webhook_id,
            }
        )
        if min_latency_increase_percent is not UNSET:
            field_dict["min_latency_increase_percent"] = min_latency_increase_percent
        if min_added_execution_ms_per_minute is not UNSET:
            field_dict["min_added_execution_ms_per_minute"] = min_added_execution_ms_per_minute

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        webhook_id = d.pop("webhook_id")

        min_latency_increase_percent = d.pop("min_latency_increase_percent", UNSET)

        min_added_execution_ms_per_minute = d.pop("min_added_execution_ms_per_minute", UNSET)

        set_postgres_promotion_query_alert_request = cls(
            webhook_id=webhook_id,
            min_latency_increase_percent=min_latency_increase_percent,
            min_added_execution_ms_per_minute=min_added_execution_ms_per_minute,
        )

        set_postgres_promotion_query_alert_request.additional_properties = d
        return set_postgres_promotion_query_alert_request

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
