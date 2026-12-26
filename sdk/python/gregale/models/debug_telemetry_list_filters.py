from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.debug_telemetry_list_filters_method import (
    DebugTelemetryListFiltersMethod,
    check_debug_telemetry_list_filters_method,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="DebugTelemetryListFilters")


@_attrs_define
class DebugTelemetryListFilters:
    """Normalized server-side filters echoed by a request telemetry page."""

    route: str | Unset = UNSET
    """Requested route label."""
    exact_route: bool | Unset = UNSET
    warm_only: bool | Unset = UNSET
    deployment_id: UUID | Unset = UNSET
    status: int | Unset = UNSET
    method: DebugTelemetryListFiltersMethod | Unset = UNSET
    min_status: int | Unset = UNSET
    cold_boot: bool | Unset = UNSET
    consumer_id: str | Unset = UNSET
    """Consumer UUID, or __anonymous__ for anonymous traffic."""
    min_latency_ms: int | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        route = self.route

        exact_route = self.exact_route

        warm_only = self.warm_only

        deployment_id: str | Unset = UNSET
        if not isinstance(self.deployment_id, Unset):
            deployment_id = str(self.deployment_id)

        status = self.status

        method: str | Unset = UNSET
        if not isinstance(self.method, Unset):
            method = self.method

        min_status = self.min_status

        cold_boot = self.cold_boot

        consumer_id = self.consumer_id

        min_latency_ms = self.min_latency_ms

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update({})
        if route is not UNSET:
            field_dict["route"] = route
        if exact_route is not UNSET:
            field_dict["exact_route"] = exact_route
        if warm_only is not UNSET:
            field_dict["warm_only"] = warm_only
        if deployment_id is not UNSET:
            field_dict["deployment_id"] = deployment_id
        if status is not UNSET:
            field_dict["status"] = status
        if method is not UNSET:
            field_dict["method"] = method
        if min_status is not UNSET:
            field_dict["min_status"] = min_status
        if cold_boot is not UNSET:
            field_dict["cold_boot"] = cold_boot
        if consumer_id is not UNSET:
            field_dict["consumer_id"] = consumer_id
        if min_latency_ms is not UNSET:
            field_dict["min_latency_ms"] = min_latency_ms

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        route = d.pop("route", UNSET)

        exact_route = d.pop("exact_route", UNSET)

        warm_only = d.pop("warm_only", UNSET)

        _deployment_id = d.pop("deployment_id", UNSET)
        deployment_id: UUID | Unset
        if isinstance(_deployment_id, Unset):
            deployment_id = UNSET
        else:
            deployment_id = UUID(_deployment_id)

        status = d.pop("status", UNSET)

        _method = d.pop("method", UNSET)
        method: DebugTelemetryListFiltersMethod | Unset
        if isinstance(_method, Unset):
            method = UNSET
        else:
            method = check_debug_telemetry_list_filters_method(_method)

        min_status = d.pop("min_status", UNSET)

        cold_boot = d.pop("cold_boot", UNSET)

        consumer_id = d.pop("consumer_id", UNSET)

        min_latency_ms = d.pop("min_latency_ms", UNSET)

        debug_telemetry_list_filters = cls(
            route=route,
            exact_route=exact_route,
            warm_only=warm_only,
            deployment_id=deployment_id,
            status=status,
            method=method,
            min_status=min_status,
            cold_boot=cold_boot,
            consumer_id=consumer_id,
            min_latency_ms=min_latency_ms,
        )

        debug_telemetry_list_filters.additional_properties = d
        return debug_telemetry_list_filters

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
