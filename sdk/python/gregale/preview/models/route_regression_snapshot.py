from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.route_monitor_regression_incident import RouteMonitorRegressionIncident
    from ..models.route_regression_path_sample import RouteRegressionPathSample


T = TypeVar("T", bound="RouteRegressionSnapshot")


@_attrs_define
class RouteRegressionSnapshot:
    """Route latency measured over one window of a regression."""

    saved_at: datetime.datetime
    incident: RouteMonitorRegressionIncident
    """A route's latest regression, ordered by conservative estimated impact among open incidents."""
    baseline_paths: list[RouteRegressionPathSample] | Unset = UNSET
    current_paths: list[RouteRegressionPathSample] | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        saved_at = self.saved_at.isoformat()

        incident = self.incident.to_dict()

        baseline_paths: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.baseline_paths, Unset):
            baseline_paths = []
            for baseline_paths_item_data in self.baseline_paths:
                baseline_paths_item = baseline_paths_item_data.to_dict()
                baseline_paths.append(baseline_paths_item)

        current_paths: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.current_paths, Unset):
            current_paths = []
            for current_paths_item_data in self.current_paths:
                current_paths_item = current_paths_item_data.to_dict()
                current_paths.append(current_paths_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "saved_at": saved_at,
                "incident": incident,
            }
        )
        if baseline_paths is not UNSET:
            field_dict["baseline_paths"] = baseline_paths
        if current_paths is not UNSET:
            field_dict["current_paths"] = current_paths

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.route_monitor_regression_incident import RouteMonitorRegressionIncident
        from ..models.route_regression_path_sample import RouteRegressionPathSample

        d = dict(src_dict)
        saved_at = datetime.datetime.fromisoformat(d.pop("saved_at"))

        incident = RouteMonitorRegressionIncident.from_dict(d.pop("incident"))

        _baseline_paths = d.pop("baseline_paths", UNSET)
        baseline_paths: list[RouteRegressionPathSample] | Unset = UNSET
        if _baseline_paths is not UNSET:
            baseline_paths = []
            for baseline_paths_item_data in _baseline_paths:
                baseline_paths_item = RouteRegressionPathSample.from_dict(baseline_paths_item_data)

                baseline_paths.append(baseline_paths_item)

        _current_paths = d.pop("current_paths", UNSET)
        current_paths: list[RouteRegressionPathSample] | Unset = UNSET
        if _current_paths is not UNSET:
            current_paths = []
            for current_paths_item_data in _current_paths:
                current_paths_item = RouteRegressionPathSample.from_dict(current_paths_item_data)

                current_paths.append(current_paths_item)

        route_regression_snapshot = cls(
            saved_at=saved_at,
            incident=incident,
            baseline_paths=baseline_paths,
            current_paths=current_paths,
        )

        route_regression_snapshot.additional_properties = d
        return route_regression_snapshot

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
