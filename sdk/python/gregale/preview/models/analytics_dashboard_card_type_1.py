from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define

if TYPE_CHECKING:
    from ..models.analytics_dashboard_fix_retention import AnalyticsDashboardFixRetention


T = TypeVar("T", bound="AnalyticsDashboardCardType1")


@_attrs_define
class AnalyticsDashboardCardType1:
    fix_retention: AnalyticsDashboardFixRetention
    """Analytics dashboard fix retention."""

    def to_dict(self) -> dict[str, Any]:
        fix_retention = self.fix_retention.to_dict()

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "fix_retention": fix_retention,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.analytics_dashboard_fix_retention import AnalyticsDashboardFixRetention

        d = dict(src_dict)
        fix_retention = AnalyticsDashboardFixRetention.from_dict(d.pop("fix_retention"))

        analytics_dashboard_card_type_1 = cls(
            fix_retention=fix_retention,
        )

        return analytics_dashboard_card_type_1
