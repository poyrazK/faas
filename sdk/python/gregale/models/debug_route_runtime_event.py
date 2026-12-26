from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.debug_route_runtime_event_kind import DebugRouteRuntimeEventKind, check_debug_route_runtime_event_kind
from ..types import UNSET, Unset

T = TypeVar("T", bound="DebugRouteRuntimeEvent")


@_attrs_define
class DebugRouteRuntimeEvent:
    """Terminal scheduler observation for an instance in the route sample. Excludes the event body."""

    at: datetime.datetime
    kind: DebugRouteRuntimeEventKind
    app_id: UUID
    deployment_id: UUID
    instance_id: str
    peak_mb: int | Unset = UNSET
    plan_mb: int | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        at = self.at.isoformat()

        kind: str = self.kind

        app_id = str(self.app_id)

        deployment_id = str(self.deployment_id)

        instance_id = self.instance_id

        peak_mb = self.peak_mb

        plan_mb = self.plan_mb

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "at": at,
                "kind": kind,
                "app_id": app_id,
                "deployment_id": deployment_id,
                "instance_id": instance_id,
            }
        )
        if peak_mb is not UNSET:
            field_dict["peak_mb"] = peak_mb
        if plan_mb is not UNSET:
            field_dict["plan_mb"] = plan_mb

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        at = datetime.datetime.fromisoformat(d.pop("at"))

        kind = check_debug_route_runtime_event_kind(d.pop("kind"))

        app_id = UUID(d.pop("app_id"))

        deployment_id = UUID(d.pop("deployment_id"))

        instance_id = d.pop("instance_id")

        peak_mb = d.pop("peak_mb", UNSET)

        plan_mb = d.pop("plan_mb", UNSET)

        debug_route_runtime_event = cls(
            at=at,
            kind=kind,
            app_id=app_id,
            deployment_id=deployment_id,
            instance_id=instance_id,
            peak_mb=peak_mb,
            plan_mb=plan_mb,
        )

        debug_route_runtime_event.additional_properties = d
        return debug_route_runtime_event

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
