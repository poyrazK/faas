from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.debug_compare_before_after import DebugCompareBeforeAfter
    from ..models.debug_compare_rollout_stage_result import DebugCompareRolloutStageResult
    from ..models.debug_compare_route_stats import DebugCompareRouteStats
    from ..models.debug_compare_trace_breakdown import DebugCompareTraceBreakdown


T = TypeVar("T", bound="DebugCompareResponse")


@_attrs_define
class DebugCompareResponse:
    """POST response from /v1/apps/{slug}/debug/compare."""

    source: UUID
    mirror: UUID
    routes: list[DebugCompareRouteStats]
    app_id: UUID | Unset = UNSET
    """App identity; present on servers supporting comparison-window metadata."""
    since: str | Unset = UNSET
    """Effective lookback after the current retention cutoff; native default is 1h."""
    window_start: datetime.datetime | Unset = UNSET
    window_end: datetime.datetime | Unset = UNSET
    retention_clamped: bool | Unset = UNSET
    """Whether the requested start was moved to the current plan-retention cutoff."""
    server_error_min_requests: int | Unset = UNSET
    """Minimum represented requests per release on a route for a qualified 5xx rate change."""
    slow_request_threshold_ms: int | Unset = UNSET
    """Inclusive recorded latency cutoff in milliseconds for slow-request counts on both sides."""
    route_filter: str | Unset = UNSET
    """Applied exact route filter; omitted for all routes."""
    before_after: DebugCompareBeforeAfter | Unset = UNSET
    """Two effective UTC windows for the selected release pair."""
    rollout_stage: DebugCompareRolloutStageResult | Unset = UNSET
    """Stage selection, effective comparison window, and coverage requirements for a canary comparison."""
    trace_breakdown: DebugCompareTraceBreakdown | Unset = UNSET
    """Observed patterns in a recent bounded sample of individually retained slow requests on each release."""
    snapshot_proof: str | Unset = UNSET
    """Verification proof for saving this exact response to release history."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        source = str(self.source)

        mirror = str(self.mirror)

        routes = []
        for routes_item_data in self.routes:
            routes_item = routes_item_data.to_dict()
            routes.append(routes_item)

        app_id: str | Unset = UNSET
        if not isinstance(self.app_id, Unset):
            app_id = str(self.app_id)

        since = self.since

        window_start: str | Unset = UNSET
        if not isinstance(self.window_start, Unset):
            window_start = self.window_start.isoformat()

        window_end: str | Unset = UNSET
        if not isinstance(self.window_end, Unset):
            window_end = self.window_end.isoformat()

        retention_clamped = self.retention_clamped

        server_error_min_requests = self.server_error_min_requests

        slow_request_threshold_ms = self.slow_request_threshold_ms

        route_filter = self.route_filter

        before_after: dict[str, Any] | Unset = UNSET
        if not isinstance(self.before_after, Unset):
            before_after = self.before_after.to_dict()

        rollout_stage: dict[str, Any] | Unset = UNSET
        if not isinstance(self.rollout_stage, Unset):
            rollout_stage = self.rollout_stage.to_dict()

        trace_breakdown: dict[str, Any] | Unset = UNSET
        if not isinstance(self.trace_breakdown, Unset):
            trace_breakdown = self.trace_breakdown.to_dict()

        snapshot_proof = self.snapshot_proof

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "source": source,
                "mirror": mirror,
                "routes": routes,
            }
        )
        if app_id is not UNSET:
            field_dict["app_id"] = app_id
        if since is not UNSET:
            field_dict["since"] = since
        if window_start is not UNSET:
            field_dict["window_start"] = window_start
        if window_end is not UNSET:
            field_dict["window_end"] = window_end
        if retention_clamped is not UNSET:
            field_dict["retention_clamped"] = retention_clamped
        if server_error_min_requests is not UNSET:
            field_dict["server_error_min_requests"] = server_error_min_requests
        if slow_request_threshold_ms is not UNSET:
            field_dict["slow_request_threshold_ms"] = slow_request_threshold_ms
        if route_filter is not UNSET:
            field_dict["route_filter"] = route_filter
        if before_after is not UNSET:
            field_dict["before_after"] = before_after
        if rollout_stage is not UNSET:
            field_dict["rollout_stage"] = rollout_stage
        if trace_breakdown is not UNSET:
            field_dict["trace_breakdown"] = trace_breakdown
        if snapshot_proof is not UNSET:
            field_dict["snapshot_proof"] = snapshot_proof

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.debug_compare_before_after import DebugCompareBeforeAfter
        from ..models.debug_compare_rollout_stage_result import DebugCompareRolloutStageResult
        from ..models.debug_compare_route_stats import DebugCompareRouteStats
        from ..models.debug_compare_trace_breakdown import DebugCompareTraceBreakdown

        d = dict(src_dict)
        source = UUID(d.pop("source"))

        mirror = UUID(d.pop("mirror"))

        routes = []
        _routes = d.pop("routes")
        for routes_item_data in _routes:
            routes_item = DebugCompareRouteStats.from_dict(routes_item_data)

            routes.append(routes_item)

        _app_id = d.pop("app_id", UNSET)
        app_id: UUID | Unset
        if isinstance(_app_id, Unset):
            app_id = UNSET
        else:
            app_id = UUID(_app_id)

        since = d.pop("since", UNSET)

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

        retention_clamped = d.pop("retention_clamped", UNSET)

        server_error_min_requests = d.pop("server_error_min_requests", UNSET)

        slow_request_threshold_ms = d.pop("slow_request_threshold_ms", UNSET)

        route_filter = d.pop("route_filter", UNSET)

        _before_after = d.pop("before_after", UNSET)
        before_after: DebugCompareBeforeAfter | Unset
        if isinstance(_before_after, Unset):
            before_after = UNSET
        else:
            before_after = DebugCompareBeforeAfter.from_dict(_before_after)

        _rollout_stage = d.pop("rollout_stage", UNSET)
        rollout_stage: DebugCompareRolloutStageResult | Unset
        if isinstance(_rollout_stage, Unset):
            rollout_stage = UNSET
        else:
            rollout_stage = DebugCompareRolloutStageResult.from_dict(_rollout_stage)

        _trace_breakdown = d.pop("trace_breakdown", UNSET)
        trace_breakdown: DebugCompareTraceBreakdown | Unset
        if isinstance(_trace_breakdown, Unset):
            trace_breakdown = UNSET
        else:
            trace_breakdown = DebugCompareTraceBreakdown.from_dict(_trace_breakdown)

        snapshot_proof = d.pop("snapshot_proof", UNSET)

        debug_compare_response = cls(
            source=source,
            mirror=mirror,
            routes=routes,
            app_id=app_id,
            since=since,
            window_start=window_start,
            window_end=window_end,
            retention_clamped=retention_clamped,
            server_error_min_requests=server_error_min_requests,
            slow_request_threshold_ms=slow_request_threshold_ms,
            route_filter=route_filter,
            before_after=before_after,
            rollout_stage=rollout_stage,
            trace_breakdown=trace_breakdown,
            snapshot_proof=snapshot_proof,
        )

        debug_compare_response.additional_properties = d
        return debug_compare_response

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
