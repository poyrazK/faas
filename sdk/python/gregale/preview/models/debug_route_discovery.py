from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.debug_route_discovery_coverage import DebugRouteDiscoveryCoverage, check_debug_route_discovery_coverage
from ..models.debug_route_startup_group import DebugRouteStartupGroup, check_debug_route_startup_group
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.debug_route_finding import DebugRouteFinding
    from ..models.debug_route_latency_finding import DebugRouteLatencyFinding


T = TypeVar("T", bound="DebugRouteDiscovery")


@_attrs_define
class DebugRouteDiscovery:
    """Ranked route findings and attribution status for a closed window."""

    app_id: UUID
    scope: str
    window_start: datetime.datetime
    window_end: datetime.datetime
    serving_deployment_ids: list[UUID]
    coverage: DebugRouteDiscoveryCoverage
    attribution_incomplete: bool
    """Some observed request traffic lacks an exact route label."""
    findings: list[DebugRouteFinding]
    truncated: bool
    """More routes had findings than fit in this response."""
    project_id: UUID | Unset = UNSET
    environment_id: UUID | Unset = UNSET
    reason: str | Unset = UNSET
    """Stable explanation when coverage or attributed traffic is unavailable."""
    latency: DebugRouteLatencyFinding | Unset = UNSET
    """The baseline and current latency observations for one route."""
    startup_group: DebugRouteStartupGroup | Unset = UNSET
    """Startup group selected for latency samples and route ranking."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app_id = str(self.app_id)

        scope = self.scope

        window_start = self.window_start.isoformat()

        window_end = self.window_end.isoformat()

        serving_deployment_ids = []
        for serving_deployment_ids_item_data in self.serving_deployment_ids:
            serving_deployment_ids_item = str(serving_deployment_ids_item_data)
            serving_deployment_ids.append(serving_deployment_ids_item)

        coverage: str = self.coverage

        attribution_incomplete = self.attribution_incomplete

        findings = []
        for findings_item_data in self.findings:
            findings_item = findings_item_data.to_dict()
            findings.append(findings_item)

        truncated = self.truncated

        project_id: str | Unset = UNSET
        if not isinstance(self.project_id, Unset):
            project_id = str(self.project_id)

        environment_id: str | Unset = UNSET
        if not isinstance(self.environment_id, Unset):
            environment_id = str(self.environment_id)

        reason = self.reason

        latency: dict[str, Any] | Unset = UNSET
        if not isinstance(self.latency, Unset):
            latency = self.latency.to_dict()

        startup_group: str | Unset = UNSET
        if not isinstance(self.startup_group, Unset):
            startup_group = self.startup_group

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app_id": app_id,
                "scope": scope,
                "window_start": window_start,
                "window_end": window_end,
                "serving_deployment_ids": serving_deployment_ids,
                "coverage": coverage,
                "attribution_incomplete": attribution_incomplete,
                "findings": findings,
                "truncated": truncated,
            }
        )
        if project_id is not UNSET:
            field_dict["project_id"] = project_id
        if environment_id is not UNSET:
            field_dict["environment_id"] = environment_id
        if reason is not UNSET:
            field_dict["reason"] = reason
        if latency is not UNSET:
            field_dict["latency"] = latency
        if startup_group is not UNSET:
            field_dict["startup_group"] = startup_group

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.debug_route_finding import DebugRouteFinding
        from ..models.debug_route_latency_finding import DebugRouteLatencyFinding

        d = dict(src_dict)
        app_id = UUID(d.pop("app_id"))

        scope = d.pop("scope")

        window_start = datetime.datetime.fromisoformat(d.pop("window_start"))

        window_end = datetime.datetime.fromisoformat(d.pop("window_end"))

        serving_deployment_ids = []
        _serving_deployment_ids = d.pop("serving_deployment_ids")
        for serving_deployment_ids_item_data in _serving_deployment_ids:
            serving_deployment_ids_item = UUID(serving_deployment_ids_item_data)

            serving_deployment_ids.append(serving_deployment_ids_item)

        coverage = check_debug_route_discovery_coverage(d.pop("coverage"))

        attribution_incomplete = d.pop("attribution_incomplete")

        findings = []
        _findings = d.pop("findings")
        for findings_item_data in _findings:
            findings_item = DebugRouteFinding.from_dict(findings_item_data)

            findings.append(findings_item)

        truncated = d.pop("truncated")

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

        _latency = d.pop("latency", UNSET)
        latency: DebugRouteLatencyFinding | Unset
        if isinstance(_latency, Unset):
            latency = UNSET
        else:
            latency = DebugRouteLatencyFinding.from_dict(_latency)

        _startup_group = d.pop("startup_group", UNSET)
        startup_group: DebugRouteStartupGroup | Unset
        if isinstance(_startup_group, Unset):
            startup_group = UNSET
        else:
            startup_group = check_debug_route_startup_group(_startup_group)

        debug_route_discovery = cls(
            app_id=app_id,
            scope=scope,
            window_start=window_start,
            window_end=window_end,
            serving_deployment_ids=serving_deployment_ids,
            coverage=coverage,
            attribution_incomplete=attribution_incomplete,
            findings=findings,
            truncated=truncated,
            project_id=project_id,
            environment_id=environment_id,
            reason=reason,
            latency=latency,
            startup_group=startup_group,
        )

        debug_route_discovery.additional_properties = d
        return debug_route_discovery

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
