from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.route_release_comparison import RouteReleaseComparison
    from ..models.route_traffic_release import RouteTrafficRelease


T = TypeVar("T", bound="RouteReleaseTraffic")


@_attrs_define
class RouteReleaseTraffic:
    """Release markers for a scoped route window and an optional comparison of two selected deployments."""

    app_id: str
    scope: str
    method: str
    path: str
    from_: datetime.datetime
    until: datetime.datetime
    minimum_requests: int
    minimum_latency_requests: int
    releases: list[RouteTrafficRelease]
    environment_id: str | Unset = UNSET
    releases_truncated: bool | Unset = UNSET
    comparison: RouteReleaseComparison | Unset = UNSET
    """Observed traffic and an optional advisory verdict for an exact baseline and candidate deployment pair."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app_id = self.app_id

        scope = self.scope

        method = self.method

        path = self.path

        from_ = self.from_.isoformat()

        until = self.until.isoformat()

        minimum_requests = self.minimum_requests

        minimum_latency_requests = self.minimum_latency_requests

        releases = []
        for releases_item_data in self.releases:
            releases_item = releases_item_data.to_dict()
            releases.append(releases_item)

        environment_id = self.environment_id

        releases_truncated = self.releases_truncated

        comparison: dict[str, Any] | Unset = UNSET
        if not isinstance(self.comparison, Unset):
            comparison = self.comparison.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app_id": app_id,
                "scope": scope,
                "method": method,
                "path": path,
                "from": from_,
                "until": until,
                "minimum_requests": minimum_requests,
                "minimum_latency_requests": minimum_latency_requests,
                "releases": releases,
            }
        )
        if environment_id is not UNSET:
            field_dict["environment_id"] = environment_id
        if releases_truncated is not UNSET:
            field_dict["releases_truncated"] = releases_truncated
        if comparison is not UNSET:
            field_dict["comparison"] = comparison

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.route_release_comparison import RouteReleaseComparison
        from ..models.route_traffic_release import RouteTrafficRelease

        d = dict(src_dict)
        app_id = d.pop("app_id")

        scope = d.pop("scope")

        method = d.pop("method")

        path = d.pop("path")

        from_ = datetime.datetime.fromisoformat(d.pop("from"))

        until = datetime.datetime.fromisoformat(d.pop("until"))

        minimum_requests = d.pop("minimum_requests")

        minimum_latency_requests = d.pop("minimum_latency_requests")

        releases = []
        _releases = d.pop("releases")
        for releases_item_data in _releases:
            releases_item = RouteTrafficRelease.from_dict(releases_item_data)

            releases.append(releases_item)

        environment_id = d.pop("environment_id", UNSET)

        releases_truncated = d.pop("releases_truncated", UNSET)

        _comparison = d.pop("comparison", UNSET)
        comparison: RouteReleaseComparison | Unset
        if isinstance(_comparison, Unset):
            comparison = UNSET
        else:
            comparison = RouteReleaseComparison.from_dict(_comparison)

        route_release_traffic = cls(
            app_id=app_id,
            scope=scope,
            method=method,
            path=path,
            from_=from_,
            until=until,
            minimum_requests=minimum_requests,
            minimum_latency_requests=minimum_latency_requests,
            releases=releases,
            environment_id=environment_id,
            releases_truncated=releases_truncated,
            comparison=comparison,
        )

        route_release_traffic.additional_properties = d
        return route_release_traffic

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
