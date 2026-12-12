from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.app_routes_response_source import AppRoutesResponseSource, check_app_routes_response_source
from ..types import UNSET, Unset

T = TypeVar("T", bound="AppRoutesResponse")


@_attrs_define
class AppRoutesResponse:
    """Bounded route inventory. With no selector, the app-wide response
    combines fleet observations and retained discoveries. Scoped reads
    use deployment-attributed history. Each route label is `"<METHOD> <PATH>"`
    from before edge rewrites, or the reserved `"__route_other__"` bucket
    for unclassified requests and routes beyond the observation limit.
    Collector counts describe the fleet observations. When observations
    are unavailable, retained routes may still be present.

    """

    slug: str
    routes: list[str]
    source: AppRoutesResponseSource
    collectors_expected: int
    """Active scrape-ready compute route collectors in the registry."""
    collectors_healthy: int
    """Expected collectors with a current successful Prometheus scrape."""
    cap_hit: bool = False
    """True when a route source is known to have been truncated."""
    scope: str | Unset = UNSET
    project_id: str | Unset = UNSET
    environment_id: str | Unset = UNSET
    coverage: str | Unset = UNSET
    """Source of the observation window, such as fleet_metrics, gateway_snapshot, or deployment_attributed_history."""
    window_start: datetime.datetime | Unset = UNSET
    window_end: datetime.datetime | Unset = UNSET
    app_id: str | Unset = UNSET
    retained_only_routes: list[str] | Unset = UNSET
    """Subset of routes supplied only by the durable discovery catalog."""
    observed_cap_hit: bool | Unset = UNSET
    """The observed route inventory was truncated."""
    retained_cap_hit: bool | Unset = UNSET
    """The durable discovery catalog was truncated."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        slug = self.slug

        routes = self.routes

        source: str = self.source

        collectors_expected = self.collectors_expected

        collectors_healthy = self.collectors_healthy

        cap_hit = self.cap_hit

        scope = self.scope

        project_id = self.project_id

        environment_id = self.environment_id

        coverage = self.coverage

        window_start: str | Unset = UNSET
        if not isinstance(self.window_start, Unset):
            window_start = self.window_start.isoformat()

        window_end: str | Unset = UNSET
        if not isinstance(self.window_end, Unset):
            window_end = self.window_end.isoformat()

        app_id = self.app_id

        retained_only_routes: list[str] | Unset = UNSET
        if not isinstance(self.retained_only_routes, Unset):
            retained_only_routes = self.retained_only_routes

        observed_cap_hit = self.observed_cap_hit

        retained_cap_hit = self.retained_cap_hit

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "slug": slug,
                "routes": routes,
                "source": source,
                "collectors_expected": collectors_expected,
                "collectors_healthy": collectors_healthy,
                "cap_hit": cap_hit,
            }
        )
        if scope is not UNSET:
            field_dict["scope"] = scope
        if project_id is not UNSET:
            field_dict["project_id"] = project_id
        if environment_id is not UNSET:
            field_dict["environment_id"] = environment_id
        if coverage is not UNSET:
            field_dict["coverage"] = coverage
        if window_start is not UNSET:
            field_dict["window_start"] = window_start
        if window_end is not UNSET:
            field_dict["window_end"] = window_end
        if app_id is not UNSET:
            field_dict["app_id"] = app_id
        if retained_only_routes is not UNSET:
            field_dict["retained_only_routes"] = retained_only_routes
        if observed_cap_hit is not UNSET:
            field_dict["observed_cap_hit"] = observed_cap_hit
        if retained_cap_hit is not UNSET:
            field_dict["retained_cap_hit"] = retained_cap_hit

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        slug = d.pop("slug")

        routes = cast(list[str], d.pop("routes"))

        source = check_app_routes_response_source(d.pop("source"))

        collectors_expected = d.pop("collectors_expected")

        collectors_healthy = d.pop("collectors_healthy")

        cap_hit = d.pop("cap_hit")

        scope = d.pop("scope", UNSET)

        project_id = d.pop("project_id", UNSET)

        environment_id = d.pop("environment_id", UNSET)

        coverage = d.pop("coverage", UNSET)

        _window_start = d.pop("window_start", UNSET)
        window_start: datetime.datetime | Unset
        if isinstance(_window_start, Unset):
            window_start = UNSET
        else:
            window_start = datetime.datetime.fromisoformat(_window_start)

        _window_end = d.pop("window_end", UNSET)
        window_end: datetime.datetime | Unset
        if isinstance(_window_end, Unset):
            window_end = UNSET
        else:
            window_end = datetime.datetime.fromisoformat(_window_end)

        app_id = d.pop("app_id", UNSET)

        retained_only_routes = cast(list[str], d.pop("retained_only_routes", UNSET))

        observed_cap_hit = d.pop("observed_cap_hit", UNSET)

        retained_cap_hit = d.pop("retained_cap_hit", UNSET)

        app_routes_response = cls(
            slug=slug,
            routes=routes,
            source=source,
            collectors_expected=collectors_expected,
            collectors_healthy=collectors_healthy,
            cap_hit=cap_hit,
            scope=scope,
            project_id=project_id,
            environment_id=environment_id,
            coverage=coverage,
            window_start=window_start,
            window_end=window_end,
            app_id=app_id,
            retained_only_routes=retained_only_routes,
            observed_cap_hit=observed_cap_hit,
            retained_cap_hit=retained_cap_hit,
        )

        app_routes_response.additional_properties = d
        return app_routes_response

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
