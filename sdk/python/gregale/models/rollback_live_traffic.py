from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="RollbackLiveTraffic")


@_attrs_define
class RollbackLiveTraffic:
    """Restored production route checks over two consecutive one-minute windows. Latency evidence identifies a breached
    route or the route closest to its p95 budget on success.

    """

    status: str
    """ One of pending, checking, passed, failed, skipped or stopped. A withdrawn stage may be stopped before enough
    traffic arrives. """
    monitor_revision: int
    verify_latency: bool | Unset = UNSET
    """ Require p95 verification in addition to any configured 5xx budgets. """
    reason: str | Unset = UNSET
    route_generation: int | Unset = UNSET
    deadline: datetime.datetime | Unset = UNSET
    checked_at: datetime.datetime | Unset = UNSET
    observe_after: datetime.datetime | Unset = UNSET
    window_start: datetime.datetime | Unset = UNSET
    window_end: datetime.datetime | Unset = UNSET
    method: str | Unset = UNSET
    path: str | Unset = UNSET
    max_5xx_rate_bps: int | Unset = UNSET
    requests: list[int] | Unset = UNSET
    server_errors: list[int] | Unset = UNSET
    max_p95_ms: int | Unset = UNSET
    p95_latency_ms: list[float] | Unset = UNSET
    """ Estimated p95 in milliseconds for each window, oldest first. """
    latency_requests: list[int] | Unset = UNSET
    """ Eligible request counts corresponding to the two p95 values. """
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status = self.status

        monitor_revision = self.monitor_revision

        verify_latency = self.verify_latency

        reason = self.reason

        route_generation = self.route_generation

        deadline: str | Unset = UNSET
        if not isinstance(self.deadline, Unset):
            deadline = self.deadline.isoformat()

        checked_at: str | Unset = UNSET
        if not isinstance(self.checked_at, Unset):
            checked_at = self.checked_at.isoformat()

        observe_after: str | Unset = UNSET
        if not isinstance(self.observe_after, Unset):
            observe_after = self.observe_after.isoformat()

        window_start: str | Unset = UNSET
        if not isinstance(self.window_start, Unset):
            window_start = self.window_start.isoformat()

        window_end: str | Unset = UNSET
        if not isinstance(self.window_end, Unset):
            window_end = self.window_end.isoformat()

        method = self.method

        path = self.path

        max_5xx_rate_bps = self.max_5xx_rate_bps

        requests: list[int] | Unset = UNSET
        if not isinstance(self.requests, Unset):
            requests = self.requests

        server_errors: list[int] | Unset = UNSET
        if not isinstance(self.server_errors, Unset):
            server_errors = self.server_errors

        max_p95_ms = self.max_p95_ms

        p95_latency_ms: list[float] | Unset = UNSET
        if not isinstance(self.p95_latency_ms, Unset):
            p95_latency_ms = self.p95_latency_ms

        latency_requests: list[int] | Unset = UNSET
        if not isinstance(self.latency_requests, Unset):
            latency_requests = self.latency_requests

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "monitor_revision": monitor_revision,
            }
        )
        if verify_latency is not UNSET:
            field_dict["verify_latency"] = verify_latency
        if reason is not UNSET:
            field_dict["reason"] = reason
        if route_generation is not UNSET:
            field_dict["route_generation"] = route_generation
        if deadline is not UNSET:
            field_dict["deadline"] = deadline
        if checked_at is not UNSET:
            field_dict["checked_at"] = checked_at
        if observe_after is not UNSET:
            field_dict["observe_after"] = observe_after
        if window_start is not UNSET:
            field_dict["window_start"] = window_start
        if window_end is not UNSET:
            field_dict["window_end"] = window_end
        if method is not UNSET:
            field_dict["method"] = method
        if path is not UNSET:
            field_dict["path"] = path
        if max_5xx_rate_bps is not UNSET:
            field_dict["max_5xx_rate_bps"] = max_5xx_rate_bps
        if requests is not UNSET:
            field_dict["requests"] = requests
        if server_errors is not UNSET:
            field_dict["server_errors"] = server_errors
        if max_p95_ms is not UNSET:
            field_dict["max_p95_ms"] = max_p95_ms
        if p95_latency_ms is not UNSET:
            field_dict["p95_latency_ms"] = p95_latency_ms
        if latency_requests is not UNSET:
            field_dict["latency_requests"] = latency_requests

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        status = d.pop("status")

        monitor_revision = d.pop("monitor_revision")

        verify_latency = d.pop("verify_latency", UNSET)

        reason = d.pop("reason", UNSET)

        route_generation = d.pop("route_generation", UNSET)

        _deadline = d.pop("deadline", UNSET)
        deadline: datetime.datetime | Unset
        if isinstance(_deadline, Unset):
            deadline = UNSET
        else:
            deadline = datetime.datetime.fromisoformat(_deadline)

        _checked_at = d.pop("checked_at", UNSET)
        checked_at: datetime.datetime | Unset
        if isinstance(_checked_at, Unset):
            checked_at = UNSET
        else:
            checked_at = datetime.datetime.fromisoformat(_checked_at)

        _observe_after = d.pop("observe_after", UNSET)
        observe_after: datetime.datetime | Unset
        if isinstance(_observe_after, Unset):
            observe_after = UNSET
        else:
            observe_after = datetime.datetime.fromisoformat(_observe_after)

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

        method = d.pop("method", UNSET)

        path = d.pop("path", UNSET)

        max_5xx_rate_bps = d.pop("max_5xx_rate_bps", UNSET)

        requests = cast(list[int], d.pop("requests", UNSET))

        server_errors = cast(list[int], d.pop("server_errors", UNSET))

        max_p95_ms = d.pop("max_p95_ms", UNSET)

        p95_latency_ms = cast(list[float], d.pop("p95_latency_ms", UNSET))

        latency_requests = cast(list[int], d.pop("latency_requests", UNSET))

        rollback_live_traffic = cls(
            status=status,
            monitor_revision=monitor_revision,
            verify_latency=verify_latency,
            reason=reason,
            route_generation=route_generation,
            deadline=deadline,
            checked_at=checked_at,
            observe_after=observe_after,
            window_start=window_start,
            window_end=window_end,
            method=method,
            path=path,
            max_5xx_rate_bps=max_5xx_rate_bps,
            requests=requests,
            server_errors=server_errors,
            max_p95_ms=max_p95_ms,
            p95_latency_ms=p95_latency_ms,
            latency_requests=latency_requests,
        )

        rollback_live_traffic.additional_properties = d
        return rollback_live_traffic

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
