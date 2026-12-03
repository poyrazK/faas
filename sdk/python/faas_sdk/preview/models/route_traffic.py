from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.route_traffic_window import RouteTrafficWindow


T = TypeVar("T", bound="RouteTraffic")


@_attrs_define
class RouteTraffic:
    """Settled telemetry and delivery coverage for an HTTP method and route in a selected window."""

    app_id: str
    method: str
    path: str
    from_: datetime.datetime
    until: datetime.datetime
    scope: str | Unset = UNSET
    environment_id: str | Unset = UNSET
    telemetry_complete: bool | Unset = UNSET
    telemetry_gaps: list[str] | Unset = UNSET
    requests: int | Unset = UNSET
    error_rate_pct: float | Unset = UNSET
    p95_ms: int | Unset = UNSET
    last_observed_at: datetime.datetime | Unset = UNSET
    previous: RouteTrafficWindow | Unset = UNSET
    """Half-open comparison window with independent coverage. The request count, error rate and p95 are omitted if
    the full window is unavailable."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app_id = self.app_id

        method = self.method

        path = self.path

        from_ = self.from_.isoformat()

        until = self.until.isoformat()

        scope = self.scope

        environment_id = self.environment_id

        telemetry_complete = self.telemetry_complete

        telemetry_gaps: list[str] | Unset = UNSET
        if not isinstance(self.telemetry_gaps, Unset):
            telemetry_gaps = self.telemetry_gaps

        requests = self.requests

        error_rate_pct = self.error_rate_pct

        p95_ms = self.p95_ms

        last_observed_at: str | Unset = UNSET
        if not isinstance(self.last_observed_at, Unset):
            last_observed_at = self.last_observed_at.isoformat()

        previous: dict[str, Any] | Unset = UNSET
        if not isinstance(self.previous, Unset):
            previous = self.previous.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app_id": app_id,
                "method": method,
                "path": path,
                "from": from_,
                "until": until,
            }
        )
        if scope is not UNSET:
            field_dict["scope"] = scope
        if environment_id is not UNSET:
            field_dict["environment_id"] = environment_id
        if telemetry_complete is not UNSET:
            field_dict["telemetry_complete"] = telemetry_complete
        if telemetry_gaps is not UNSET:
            field_dict["telemetry_gaps"] = telemetry_gaps
        if requests is not UNSET:
            field_dict["requests"] = requests
        if error_rate_pct is not UNSET:
            field_dict["error_rate_pct"] = error_rate_pct
        if p95_ms is not UNSET:
            field_dict["p95_ms"] = p95_ms
        if last_observed_at is not UNSET:
            field_dict["last_observed_at"] = last_observed_at
        if previous is not UNSET:
            field_dict["previous"] = previous

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.route_traffic_window import RouteTrafficWindow

        d = dict(src_dict)
        app_id = d.pop("app_id")

        method = d.pop("method")

        path = d.pop("path")

        from_ = datetime.datetime.fromisoformat(d.pop("from"))

        until = datetime.datetime.fromisoformat(d.pop("until"))

        scope = d.pop("scope", UNSET)

        environment_id = d.pop("environment_id", UNSET)

        telemetry_complete = d.pop("telemetry_complete", UNSET)

        telemetry_gaps = cast(list[str], d.pop("telemetry_gaps", UNSET))

        requests = d.pop("requests", UNSET)

        error_rate_pct = d.pop("error_rate_pct", UNSET)

        p95_ms = d.pop("p95_ms", UNSET)

        _last_observed_at = d.pop("last_observed_at", UNSET)
        last_observed_at: datetime.datetime | Unset
        if isinstance(_last_observed_at, Unset):
            last_observed_at = UNSET
        else:
            last_observed_at = datetime.datetime.fromisoformat(_last_observed_at)

        _previous = d.pop("previous", UNSET)
        previous: RouteTrafficWindow | Unset
        if isinstance(_previous, Unset):
            previous = UNSET
        else:
            previous = RouteTrafficWindow.from_dict(_previous)

        route_traffic = cls(
            app_id=app_id,
            method=method,
            path=path,
            from_=from_,
            until=until,
            scope=scope,
            environment_id=environment_id,
            telemetry_complete=telemetry_complete,
            telemetry_gaps=telemetry_gaps,
            requests=requests,
            error_rate_pct=error_rate_pct,
            p95_ms=p95_ms,
            last_observed_at=last_observed_at,
            previous=previous,
        )

        route_traffic.additional_properties = d
        return route_traffic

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
