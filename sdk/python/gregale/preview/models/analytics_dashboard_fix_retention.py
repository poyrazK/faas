from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define

from ..models.analytics_dashboard_fix_retention_follow_up_days import (
    AnalyticsDashboardFixRetentionFollowUpDays,
    check_analytics_dashboard_fix_retention_follow_up_days,
)

T = TypeVar("T", bound="AnalyticsDashboardFixRetention")


@_attrs_define
class AnalyticsDashboardFixRetention:
    """Analytics dashboard fix retention."""

    review: UUID
    recovery: UUID
    activation: UUID
    segment: int
    follow_up_days: AnalyticsDashboardFixRetentionFollowUpDays

    def to_dict(self) -> dict[str, Any]:
        review = str(self.review)

        recovery = str(self.recovery)

        activation = str(self.activation)

        segment = self.segment

        follow_up_days: int = self.follow_up_days

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "review": review,
                "recovery": recovery,
                "activation": activation,
                "segment": segment,
                "follow_up_days": follow_up_days,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        review = UUID(d.pop("review"))

        recovery = UUID(d.pop("recovery"))

        activation = UUID(d.pop("activation"))

        segment = d.pop("segment")

        follow_up_days = check_analytics_dashboard_fix_retention_follow_up_days(d.pop("follow_up_days"))

        analytics_dashboard_fix_retention = cls(
            review=review,
            recovery=recovery,
            activation=activation,
            segment=segment,
            follow_up_days=follow_up_days,
        )

        return analytics_dashboard_fix_retention
