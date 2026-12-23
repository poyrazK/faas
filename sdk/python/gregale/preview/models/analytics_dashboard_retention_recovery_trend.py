from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define

T = TypeVar("T", bound="AnalyticsDashboardRetentionRecoveryTrend")


@_attrs_define
class AnalyticsDashboardRetentionRecoveryTrend:
    """Analytics dashboard retention recovery trend."""

    report_key: str
    alert_id: UUID
    cohort_id: UUID
    """Finalized follow-up that defines the matching series."""

    def to_dict(self) -> dict[str, Any]:
        report_key = self.report_key

        alert_id = str(self.alert_id)

        cohort_id = str(self.cohort_id)

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "report_key": report_key,
                "alert_id": alert_id,
                "cohort_id": cohort_id,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        report_key = d.pop("report_key")

        alert_id = UUID(d.pop("alert_id"))

        cohort_id = UUID(d.pop("cohort_id"))

        analytics_dashboard_retention_recovery_trend = cls(
            report_key=report_key,
            alert_id=alert_id,
            cohort_id=cohort_id,
        )

        return analytics_dashboard_retention_recovery_trend
