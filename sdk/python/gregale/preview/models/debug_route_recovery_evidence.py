from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.debug_route_recovery_evidence_coverage import (
    DebugRouteRecoveryEvidenceCoverage,
    check_debug_route_recovery_evidence_coverage,
)
from ..models.debug_route_startup_group import DebugRouteStartupGroup, check_debug_route_startup_group
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.debug_route_latency_sample import DebugRouteLatencySample
    from ..models.debug_route_latency_startup_samples import DebugRouteLatencyStartupSamples
    from ..models.debug_route_latency_startup_window import DebugRouteLatencyStartupWindow
    from ..models.debug_route_latency_window import DebugRouteLatencyWindow
    from ..models.debug_route_recovery_example import DebugRouteRecoveryExample
    from ..models.debug_route_rollout_comparison import DebugRouteRolloutComparison
    from ..models.debug_route_runtime_event import DebugRouteRuntimeEvent
    from ..models.debug_route_selector import DebugRouteSelector
    from ..models.debug_route_successful_sample import DebugRouteSuccessfulSample


T = TypeVar("T", bound="DebugRouteRecoveryEvidence")


@_attrs_define
class DebugRouteRecoveryEvidence:
    """Request counts and retained evidence for one route and window."""

    app_id: UUID
    scope: str
    route: DebugRouteSelector
    """An HTTP method and exact normalized telemetry path."""
    window_start: datetime.datetime
    window_end: datetime.datetime
    serving_deployment_ids: list[UUID]
    coverage: DebugRouteRecoveryEvidenceCoverage
    request_count: int
    server_errors: int
    project_id: UUID | Unset = UNSET
    environment_id: UUID | Unset = UNSET
    reason: str | Unset = UNSET
    """Stable explanation when coverage is unavailable."""
    example: DebugRouteRecoveryExample | Unset = UNSET
    """A retained 5xx request record from the route window."""
    failure_samples: list[DebugRouteRecoveryExample] | Unset = UNSET
    rollout_comparison: DebugRouteRolloutComparison | Unset = UNSET
    """Recorded rollout boundaries and available route telemetry for the adjacent full windows."""
    successful_sample: DebugRouteSuccessfulSample | Unset = UNSET
    """A retained 2xx request paired with a 5xx from the same release."""
    runtime_events: list[DebugRouteRuntimeEvent] | Unset = UNSET
    """Matching terminal events, newest first. Omitted when unavailable or incomplete."""
    runtime_events_unavailable: bool | Unset = UNSET
    """True when runtime events were requested but could not be read. An omitted runtime_events list then does not
    mean no events."""
    latency: DebugRouteLatencyWindow | Unset = UNSET
    """Count-weighted latency for a route on one release and window."""
    latency_sample: DebugRouteLatencySample | Unset = UNSET
    """One retained request with its deployment and measured latency."""
    startup_breakdown: DebugRouteLatencyStartupWindow | Unset = UNSET
    """Warm and cold-start latency measurements in one window."""
    startup_samples: DebugRouteLatencyStartupSamples | Unset = UNSET
    """Individual retained requests at or above their startup group's p95 in the observed window. An empty object
    means no eligible individual requests were retained."""
    startup_group: DebugRouteStartupGroup | Unset = UNSET
    """Startup group selected for latency samples and route ranking."""
    startup_comparison_sample: DebugRouteLatencySample | Unset = UNSET
    """One retained request with its deployment and measured latency."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app_id = str(self.app_id)

        scope = self.scope

        route = self.route.to_dict()

        window_start = self.window_start.isoformat()

        window_end = self.window_end.isoformat()

        serving_deployment_ids = []
        for serving_deployment_ids_item_data in self.serving_deployment_ids:
            serving_deployment_ids_item = str(serving_deployment_ids_item_data)
            serving_deployment_ids.append(serving_deployment_ids_item)

        coverage: str = self.coverage

        request_count = self.request_count

        server_errors = self.server_errors

        project_id: str | Unset = UNSET
        if not isinstance(self.project_id, Unset):
            project_id = str(self.project_id)

        environment_id: str | Unset = UNSET
        if not isinstance(self.environment_id, Unset):
            environment_id = str(self.environment_id)

        reason = self.reason

        example: dict[str, Any] | Unset = UNSET
        if not isinstance(self.example, Unset):
            example = self.example.to_dict()

        failure_samples: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.failure_samples, Unset):
            failure_samples = []
            for failure_samples_item_data in self.failure_samples:
                failure_samples_item = failure_samples_item_data.to_dict()
                failure_samples.append(failure_samples_item)

        rollout_comparison: dict[str, Any] | Unset = UNSET
        if not isinstance(self.rollout_comparison, Unset):
            rollout_comparison = self.rollout_comparison.to_dict()

        successful_sample: dict[str, Any] | Unset = UNSET
        if not isinstance(self.successful_sample, Unset):
            successful_sample = self.successful_sample.to_dict()

        runtime_events: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.runtime_events, Unset):
            runtime_events = []
            for runtime_events_item_data in self.runtime_events:
                runtime_events_item = runtime_events_item_data.to_dict()
                runtime_events.append(runtime_events_item)

        runtime_events_unavailable = self.runtime_events_unavailable

        latency: dict[str, Any] | Unset = UNSET
        if not isinstance(self.latency, Unset):
            latency = self.latency.to_dict()

        latency_sample: dict[str, Any] | Unset = UNSET
        if not isinstance(self.latency_sample, Unset):
            latency_sample = self.latency_sample.to_dict()

        startup_breakdown: dict[str, Any] | Unset = UNSET
        if not isinstance(self.startup_breakdown, Unset):
            startup_breakdown = self.startup_breakdown.to_dict()

        startup_samples: dict[str, Any] | Unset = UNSET
        if not isinstance(self.startup_samples, Unset):
            startup_samples = self.startup_samples.to_dict()

        startup_group: str | Unset = UNSET
        if not isinstance(self.startup_group, Unset):
            startup_group = self.startup_group

        startup_comparison_sample: dict[str, Any] | Unset = UNSET
        if not isinstance(self.startup_comparison_sample, Unset):
            startup_comparison_sample = self.startup_comparison_sample.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app_id": app_id,
                "scope": scope,
                "route": route,
                "window_start": window_start,
                "window_end": window_end,
                "serving_deployment_ids": serving_deployment_ids,
                "coverage": coverage,
                "request_count": request_count,
                "server_errors": server_errors,
            }
        )
        if project_id is not UNSET:
            field_dict["project_id"] = project_id
        if environment_id is not UNSET:
            field_dict["environment_id"] = environment_id
        if reason is not UNSET:
            field_dict["reason"] = reason
        if example is not UNSET:
            field_dict["example"] = example
        if failure_samples is not UNSET:
            field_dict["failure_samples"] = failure_samples
        if rollout_comparison is not UNSET:
            field_dict["rollout_comparison"] = rollout_comparison
        if successful_sample is not UNSET:
            field_dict["successful_sample"] = successful_sample
        if runtime_events is not UNSET:
            field_dict["runtime_events"] = runtime_events
        if runtime_events_unavailable is not UNSET:
            field_dict["runtime_events_unavailable"] = runtime_events_unavailable
        if latency is not UNSET:
            field_dict["latency"] = latency
        if latency_sample is not UNSET:
            field_dict["latency_sample"] = latency_sample
        if startup_breakdown is not UNSET:
            field_dict["startup_breakdown"] = startup_breakdown
        if startup_samples is not UNSET:
            field_dict["startup_samples"] = startup_samples
        if startup_group is not UNSET:
            field_dict["startup_group"] = startup_group
        if startup_comparison_sample is not UNSET:
            field_dict["startup_comparison_sample"] = startup_comparison_sample

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.debug_route_latency_sample import DebugRouteLatencySample
        from ..models.debug_route_latency_startup_samples import DebugRouteLatencyStartupSamples
        from ..models.debug_route_latency_startup_window import DebugRouteLatencyStartupWindow
        from ..models.debug_route_latency_window import DebugRouteLatencyWindow
        from ..models.debug_route_recovery_example import DebugRouteRecoveryExample
        from ..models.debug_route_rollout_comparison import DebugRouteRolloutComparison
        from ..models.debug_route_runtime_event import DebugRouteRuntimeEvent
        from ..models.debug_route_selector import DebugRouteSelector
        from ..models.debug_route_successful_sample import DebugRouteSuccessfulSample

        d = dict(src_dict)
        app_id = UUID(d.pop("app_id"))

        scope = d.pop("scope")

        route = DebugRouteSelector.from_dict(d.pop("route"))

        window_start = datetime.datetime.fromisoformat(d.pop("window_start"))

        window_end = datetime.datetime.fromisoformat(d.pop("window_end"))

        serving_deployment_ids = []
        _serving_deployment_ids = d.pop("serving_deployment_ids")
        for serving_deployment_ids_item_data in _serving_deployment_ids:
            serving_deployment_ids_item = UUID(serving_deployment_ids_item_data)

            serving_deployment_ids.append(serving_deployment_ids_item)

        coverage = check_debug_route_recovery_evidence_coverage(d.pop("coverage"))

        request_count = d.pop("request_count")

        server_errors = d.pop("server_errors")

        _project_id = d.pop("project_id", UNSET)
        project_id: UUID | Unset
        if isinstance(_project_id, Unset):
            project_id = UNSET
        else:
            project_id = UUID(_project_id)

        _environment_id = d.pop("environment_id", UNSET)
        environment_id: UUID | Unset
        if isinstance(_environment_id, Unset):
            environment_id = UNSET
        else:
            environment_id = UUID(_environment_id)

        reason = d.pop("reason", UNSET)

        _example = d.pop("example", UNSET)
        example: DebugRouteRecoveryExample | Unset
        if isinstance(_example, Unset):
            example = UNSET
        else:
            example = DebugRouteRecoveryExample.from_dict(_example)

        _failure_samples = d.pop("failure_samples", UNSET)
        failure_samples: list[DebugRouteRecoveryExample] | Unset = UNSET
        if _failure_samples is not UNSET:
            failure_samples = []
            for failure_samples_item_data in _failure_samples:
                failure_samples_item = DebugRouteRecoveryExample.from_dict(failure_samples_item_data)

                failure_samples.append(failure_samples_item)

        _rollout_comparison = d.pop("rollout_comparison", UNSET)
        rollout_comparison: DebugRouteRolloutComparison | Unset
        if isinstance(_rollout_comparison, Unset):
            rollout_comparison = UNSET
        else:
            rollout_comparison = DebugRouteRolloutComparison.from_dict(_rollout_comparison)

        _successful_sample = d.pop("successful_sample", UNSET)
        successful_sample: DebugRouteSuccessfulSample | Unset
        if isinstance(_successful_sample, Unset):
            successful_sample = UNSET
        else:
            successful_sample = DebugRouteSuccessfulSample.from_dict(_successful_sample)

        _runtime_events = d.pop("runtime_events", UNSET)
        runtime_events: list[DebugRouteRuntimeEvent] | Unset = UNSET
        if _runtime_events is not UNSET:
            runtime_events = []
            for runtime_events_item_data in _runtime_events:
                runtime_events_item = DebugRouteRuntimeEvent.from_dict(runtime_events_item_data)

                runtime_events.append(runtime_events_item)

        runtime_events_unavailable = d.pop("runtime_events_unavailable", UNSET)

        _latency = d.pop("latency", UNSET)
        latency: DebugRouteLatencyWindow | Unset
        if isinstance(_latency, Unset):
            latency = UNSET
        else:
            latency = DebugRouteLatencyWindow.from_dict(_latency)

        _latency_sample = d.pop("latency_sample", UNSET)
        latency_sample: DebugRouteLatencySample | Unset
        if isinstance(_latency_sample, Unset):
            latency_sample = UNSET
        else:
            latency_sample = DebugRouteLatencySample.from_dict(_latency_sample)

        _startup_breakdown = d.pop("startup_breakdown", UNSET)
        startup_breakdown: DebugRouteLatencyStartupWindow | Unset
        if isinstance(_startup_breakdown, Unset):
            startup_breakdown = UNSET
        else:
            startup_breakdown = DebugRouteLatencyStartupWindow.from_dict(_startup_breakdown)

        _startup_samples = d.pop("startup_samples", UNSET)
        startup_samples: DebugRouteLatencyStartupSamples | Unset
        if isinstance(_startup_samples, Unset):
            startup_samples = UNSET
        else:
            startup_samples = DebugRouteLatencyStartupSamples.from_dict(_startup_samples)

        _startup_group = d.pop("startup_group", UNSET)
        startup_group: DebugRouteStartupGroup | Unset
        if isinstance(_startup_group, Unset):
            startup_group = UNSET
        else:
            startup_group = check_debug_route_startup_group(_startup_group)

        _startup_comparison_sample = d.pop("startup_comparison_sample", UNSET)
        startup_comparison_sample: DebugRouteLatencySample | Unset
        if isinstance(_startup_comparison_sample, Unset):
            startup_comparison_sample = UNSET
        else:
            startup_comparison_sample = DebugRouteLatencySample.from_dict(_startup_comparison_sample)

        debug_route_recovery_evidence = cls(
            app_id=app_id,
            scope=scope,
            route=route,
            window_start=window_start,
            window_end=window_end,
            serving_deployment_ids=serving_deployment_ids,
            coverage=coverage,
            request_count=request_count,
            server_errors=server_errors,
            project_id=project_id,
            environment_id=environment_id,
            reason=reason,
            example=example,
            failure_samples=failure_samples,
            rollout_comparison=rollout_comparison,
            successful_sample=successful_sample,
            runtime_events=runtime_events,
            runtime_events_unavailable=runtime_events_unavailable,
            latency=latency,
            latency_sample=latency_sample,
            startup_breakdown=startup_breakdown,
            startup_samples=startup_samples,
            startup_group=startup_group,
            startup_comparison_sample=startup_comparison_sample,
        )

        debug_route_recovery_evidence.additional_properties = d
        return debug_route_recovery_evidence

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
