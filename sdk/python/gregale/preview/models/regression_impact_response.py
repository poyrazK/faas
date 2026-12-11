from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.regression_impact_route import RegressionImpactRoute


T = TypeVar("T", bound="RegressionImpactResponse")


@_attrs_define
class RegressionImpactResponse:
    """Routes affected by a latency regression and how many requests went over budget."""

    previous_from: datetime.datetime
    current_from: datetime.datetime
    until: datetime.datetime
    compared_routes: int
    insufficient_baselines: int
    incomplete_telemetry: int
    more_routes: bool
    routes: list[RegressionImpactRoute]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        previous_from = self.previous_from.isoformat()

        current_from = self.current_from.isoformat()

        until = self.until.isoformat()

        compared_routes = self.compared_routes

        insufficient_baselines = self.insufficient_baselines

        incomplete_telemetry = self.incomplete_telemetry

        more_routes = self.more_routes

        routes = []
        for routes_item_data in self.routes:
            routes_item = routes_item_data.to_dict()
            routes.append(routes_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "previous_from": previous_from,
                "current_from": current_from,
                "until": until,
                "compared_routes": compared_routes,
                "insufficient_baselines": insufficient_baselines,
                "incomplete_telemetry": incomplete_telemetry,
                "more_routes": more_routes,
                "routes": routes,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.regression_impact_route import RegressionImpactRoute

        d = dict(src_dict)
        previous_from = datetime.datetime.fromisoformat(d.pop("previous_from"))

        current_from = datetime.datetime.fromisoformat(d.pop("current_from"))

        until = datetime.datetime.fromisoformat(d.pop("until"))

        compared_routes = d.pop("compared_routes")

        insufficient_baselines = d.pop("insufficient_baselines")

        incomplete_telemetry = d.pop("incomplete_telemetry")

        more_routes = d.pop("more_routes")

        routes = []
        _routes = d.pop("routes")
        for routes_item_data in _routes:
            routes_item = RegressionImpactRoute.from_dict(routes_item_data)

            routes.append(routes_item)

        regression_impact_response = cls(
            previous_from=previous_from,
            current_from=current_from,
            until=until,
            compared_routes=compared_routes,
            insufficient_baselines=insufficient_baselines,
            incomplete_telemetry=incomplete_telemetry,
            more_routes=more_routes,
            routes=routes,
        )

        regression_impact_response.additional_properties = d
        return regression_impact_response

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
