from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define

if TYPE_CHECKING:
    from ..models.analytics_dashboard_retention_follow_up import AnalyticsDashboardRetentionFollowUp


T = TypeVar("T", bound="AnalyticsDashboardCardType2")


@_attrs_define
class AnalyticsDashboardCardType2:
    retention_follow_up: AnalyticsDashboardRetentionFollowUp
    """Analytics dashboard retention follow up."""

    def to_dict(self) -> dict[str, Any]:
        retention_follow_up = self.retention_follow_up.to_dict()

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "retention_follow_up": retention_follow_up,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.analytics_dashboard_retention_follow_up import AnalyticsDashboardRetentionFollowUp

        d = dict(src_dict)
        retention_follow_up = AnalyticsDashboardRetentionFollowUp.from_dict(d.pop("retention_follow_up"))

        analytics_dashboard_card_type_2 = cls(
            retention_follow_up=retention_follow_up,
        )

        return analytics_dashboard_card_type_2
