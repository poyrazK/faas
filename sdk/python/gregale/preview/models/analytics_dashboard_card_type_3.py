from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define

if TYPE_CHECKING:
    from ..models.analytics_dashboard_retention_recovery_trend import AnalyticsDashboardRetentionRecoveryTrend


T = TypeVar("T", bound="AnalyticsDashboardCardType3")


@_attrs_define
class AnalyticsDashboardCardType3:
    retention_recovery_trend: AnalyticsDashboardRetentionRecoveryTrend
    """Analytics dashboard retention recovery trend."""

    def to_dict(self) -> dict[str, Any]:
        retention_recovery_trend = self.retention_recovery_trend.to_dict()

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "retention_recovery_trend": retention_recovery_trend,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.analytics_dashboard_retention_recovery_trend import AnalyticsDashboardRetentionRecoveryTrend

        d = dict(src_dict)
        retention_recovery_trend = AnalyticsDashboardRetentionRecoveryTrend.from_dict(d.pop("retention_recovery_trend"))

        analytics_dashboard_card_type_3 = cls(
            retention_recovery_trend=retention_recovery_trend,
        )

        return analytics_dashboard_card_type_3
