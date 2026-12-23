from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define

T = TypeVar("T", bound="AnalyticsDashboardCardType0")


@_attrs_define
class AnalyticsDashboardCardType0:
    report_key: str

    def to_dict(self) -> dict[str, Any]:
        report_key = self.report_key

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "report_key": report_key,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        report_key = d.pop("report_key")

        analytics_dashboard_card_type_0 = cls(
            report_key=report_key,
        )

        return analytics_dashboard_card_type_0
