from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.regression_impact_route_method import RegressionImpactRouteMethod, check_regression_impact_route_method
from ..models.regression_impact_route_status import RegressionImpactRouteStatus, check_regression_impact_route_status

if TYPE_CHECKING:
    from ..models.execution_path_history_stats import ExecutionPathHistoryStats


T = TypeVar("T", bound="RegressionImpactRoute")


@_attrs_define
class RegressionImpactRoute:
    """Requests over the latency budget on one route during a regression."""

    app: str
    route: str
    method: RegressionImpactRouteMethod
    status: RegressionImpactRouteStatus
    previous: ExecutionPathHistoryStats
    """Request counts and latency for one execution path over a window."""
    current: ExecutionPathHistoryStats
    """Request counts and latency for one execution path over a window."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app = self.app

        route = self.route

        method: str = self.method

        status: str = self.status

        previous = self.previous.to_dict()

        current = self.current.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app": app,
                "route": route,
                "method": method,
                "status": status,
                "previous": previous,
                "current": current,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.execution_path_history_stats import ExecutionPathHistoryStats

        d = dict(src_dict)
        app = d.pop("app")

        route = d.pop("route")

        method = check_regression_impact_route_method(d.pop("method"))

        status = check_regression_impact_route_status(d.pop("status"))

        previous = ExecutionPathHistoryStats.from_dict(d.pop("previous"))

        current = ExecutionPathHistoryStats.from_dict(d.pop("current"))

        regression_impact_route = cls(
            app=app,
            route=route,
            method=method,
            status=status,
            previous=previous,
            current=current,
        )

        regression_impact_route.additional_properties = d
        return regression_impact_route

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
