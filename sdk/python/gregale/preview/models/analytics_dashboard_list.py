from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define

if TYPE_CHECKING:
    from ..models.analytics_dashboard import AnalyticsDashboard


T = TypeVar("T", bound="AnalyticsDashboardList")


@_attrs_define
class AnalyticsDashboardList:
    """Analytics dashboard list."""

    dashboards: list[AnalyticsDashboard]

    def to_dict(self) -> dict[str, Any]:
        dashboards = []
        for dashboards_item_data in self.dashboards:
            dashboards_item = dashboards_item_data.to_dict()
            dashboards.append(dashboards_item)

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "dashboards": dashboards,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.analytics_dashboard import AnalyticsDashboard

        d = dict(src_dict)
        dashboards = []
        _dashboards = d.pop("dashboards")
        for dashboards_item_data in _dashboards:
            dashboards_item = AnalyticsDashboard.from_dict(dashboards_item_data)

            dashboards.append(dashboards_item)

        analytics_dashboard_list = cls(
            dashboards=dashboards,
        )

        return analytics_dashboard_list
