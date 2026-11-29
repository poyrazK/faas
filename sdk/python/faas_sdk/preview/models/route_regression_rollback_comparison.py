from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.route_monitor_regression_window import RouteMonitorRegressionWindow
    from ..models.route_regression_impact import RouteRegressionImpact
    from ..models.route_regression_path_sample import RouteRegressionPathSample


T = TypeVar("T", bound="RouteRegressionRollbackComparison")


@_attrs_define
class RouteRegressionRollbackComparison:
    """
    Attributes:
        window (RouteMonitorRegressionWindow): A whole settled 15-minute window with conservative bounds for the number
            of latency budget breaches.
        impact (RouteRegressionImpact | Unset):
        paths (list[RouteRegressionPathSample] | Unset):
    """

    window: RouteMonitorRegressionWindow
    impact: RouteRegressionImpact | Unset = UNSET
    paths: list[RouteRegressionPathSample] | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        window = self.window.to_dict()

        impact: dict[str, Any] | Unset = UNSET
        if not isinstance(self.impact, Unset):
            impact = self.impact.to_dict()

        paths: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.paths, Unset):
            paths = []
            for paths_item_data in self.paths:
                paths_item = paths_item_data.to_dict()
                paths.append(paths_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "window": window,
            }
        )
        if impact is not UNSET:
            field_dict["impact"] = impact
        if paths is not UNSET:
            field_dict["paths"] = paths

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.route_monitor_regression_window import (
            RouteMonitorRegressionWindow,
        )
        from ..models.route_regression_impact import RouteRegressionImpact
        from ..models.route_regression_path_sample import RouteRegressionPathSample

        d = dict(src_dict)
        window = RouteMonitorRegressionWindow.from_dict(d.pop("window"))

        _impact = d.pop("impact", UNSET)
        impact: RouteRegressionImpact | Unset
        if isinstance(_impact, Unset):
            impact = UNSET
        else:
            impact = RouteRegressionImpact.from_dict(_impact)

        _paths = d.pop("paths", UNSET)
        paths: list[RouteRegressionPathSample] | Unset = UNSET
        if _paths is not UNSET:
            paths = []
            for paths_item_data in _paths:
                paths_item = RouteRegressionPathSample.from_dict(paths_item_data)

                paths.append(paths_item)

        route_regression_rollback_comparison = cls(
            window=window,
            impact=impact,
            paths=paths,
        )

        route_regression_rollback_comparison.additional_properties = d
        return route_regression_rollback_comparison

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
