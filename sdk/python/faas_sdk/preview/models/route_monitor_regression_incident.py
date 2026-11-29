from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.route_monitor_regression_incident_method import (
    RouteMonitorRegressionIncidentMethod,
    check_route_monitor_regression_incident_method,
)
from ..models.route_monitor_regression_incident_status import (
    RouteMonitorRegressionIncidentStatus,
    check_route_monitor_regression_incident_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.route_monitor_regression_window import RouteMonitorRegressionWindow


T = TypeVar("T", bound="RouteMonitorRegressionIncident")


@_attrs_define
class RouteMonitorRegressionIncident:
    """A route's latest regression, ordered by conservative estimated impact among open incidents."""

    id: UUID
    method: RouteMonitorRegressionIncidentMethod
    path: str
    budget_ms: int
    status: RouteMonitorRegressionIncidentStatus
    opened_at: datetime.datetime
    baseline: RouteMonitorRegressionWindow
    """ A whole settled 15-minute window with conservative bounds for the number of latency budget breaches. """
    current: RouteMonitorRegressionWindow
    """ A whole settled 15-minute window with conservative bounds for the number of latency budget breaches. """
    expected_min: float
    expected_max: float
    excess_min: float
    excess_max: float
    baseline_deployment_id: UUID | Unset = UNSET
    """ Serving release that produced the saved baseline when it differs from the observed release. """
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        method: str = self.method

        path = self.path

        budget_ms = self.budget_ms

        status: str = self.status

        opened_at = self.opened_at.isoformat()

        baseline = self.baseline.to_dict()

        current = self.current.to_dict()

        expected_min = self.expected_min

        expected_max = self.expected_max

        excess_min = self.excess_min

        excess_max = self.excess_max

        baseline_deployment_id: str | Unset = UNSET
        if not isinstance(self.baseline_deployment_id, Unset):
            baseline_deployment_id = str(self.baseline_deployment_id)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "method": method,
                "path": path,
                "budget_ms": budget_ms,
                "status": status,
                "opened_at": opened_at,
                "baseline": baseline,
                "current": current,
                "expected_min": expected_min,
                "expected_max": expected_max,
                "excess_min": excess_min,
                "excess_max": excess_max,
            }
        )
        if baseline_deployment_id is not UNSET:
            field_dict["baseline_deployment_id"] = baseline_deployment_id

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.route_monitor_regression_window import (
            RouteMonitorRegressionWindow,
        )

        d = dict(src_dict)
        id = UUID(d.pop("id"))

        method = check_route_monitor_regression_incident_method(d.pop("method"))

        path = d.pop("path")

        budget_ms = d.pop("budget_ms")

        status = check_route_monitor_regression_incident_status(d.pop("status"))

        opened_at = datetime.datetime.fromisoformat(d.pop("opened_at"))

        baseline = RouteMonitorRegressionWindow.from_dict(d.pop("baseline"))

        current = RouteMonitorRegressionWindow.from_dict(d.pop("current"))

        expected_min = d.pop("expected_min")

        expected_max = d.pop("expected_max")

        excess_min = d.pop("excess_min")

        excess_max = d.pop("excess_max")

        _baseline_deployment_id = d.pop("baseline_deployment_id", UNSET)
        baseline_deployment_id: UUID | Unset
        if isinstance(_baseline_deployment_id, Unset):
            baseline_deployment_id = UNSET
        else:
            baseline_deployment_id = UUID(_baseline_deployment_id)

        route_monitor_regression_incident = cls(
            id=id,
            method=method,
            path=path,
            budget_ms=budget_ms,
            status=status,
            opened_at=opened_at,
            baseline=baseline,
            current=current,
            expected_min=expected_min,
            expected_max=expected_max,
            excess_min=excess_min,
            excess_max=excess_max,
            baseline_deployment_id=baseline_deployment_id,
        )

        route_monitor_regression_incident.additional_properties = d
        return route_monitor_regression_incident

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
