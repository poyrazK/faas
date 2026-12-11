from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.route_monitor_regression_shadow_status import (
    RouteMonitorRegressionShadowStatus,
    check_route_monitor_regression_shadow_status,
)

if TYPE_CHECKING:
    from ..models.route_monitor_regression_incident import RouteMonitorRegressionIncident


T = TypeVar("T", bound="RouteMonitorRegressionShadow")


@_attrs_define
class RouteMonitorRegressionShadow:
    """Latest silent regression evaluation for the serving deployment and saved route budgets."""

    deployment_id: UUID
    revision: int
    evaluated_at: datetime.datetime
    window_until: datetime.datetime
    status: RouteMonitorRegressionShadowStatus
    scored_routes: int
    incidents: list[RouteMonitorRegressionIncident]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        deployment_id = str(self.deployment_id)

        revision = self.revision

        evaluated_at = self.evaluated_at.isoformat()

        window_until = self.window_until.isoformat()

        status: str = self.status

        scored_routes = self.scored_routes

        incidents = []
        for incidents_item_data in self.incidents:
            incidents_item = incidents_item_data.to_dict()
            incidents.append(incidents_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "deployment_id": deployment_id,
                "revision": revision,
                "evaluated_at": evaluated_at,
                "window_until": window_until,
                "status": status,
                "scored_routes": scored_routes,
                "incidents": incidents,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.route_monitor_regression_incident import RouteMonitorRegressionIncident

        d = dict(src_dict)
        deployment_id = UUID(d.pop("deployment_id"))

        revision = d.pop("revision")

        evaluated_at = datetime.datetime.fromisoformat(d.pop("evaluated_at"))

        window_until = datetime.datetime.fromisoformat(d.pop("window_until"))

        status = check_route_monitor_regression_shadow_status(d.pop("status"))

        scored_routes = d.pop("scored_routes")

        incidents = []
        _incidents = d.pop("incidents")
        for incidents_item_data in _incidents:
            incidents_item = RouteMonitorRegressionIncident.from_dict(incidents_item_data)

            incidents.append(incidents_item)

        route_monitor_regression_shadow = cls(
            deployment_id=deployment_id,
            revision=revision,
            evaluated_at=evaluated_at,
            window_until=window_until,
            status=status,
            scored_routes=scored_routes,
            incidents=incidents,
        )

        route_monitor_regression_shadow.additional_properties = d
        return route_monitor_regression_shadow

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
