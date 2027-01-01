from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="DebugRouteLatencySample")


@_attrs_define
class DebugRouteLatencySample:
    """One retained request with its deployment and measured latency."""

    request_id: UUID
    deployment_id: UUID
    status: int
    received_at: datetime.datetime
    latency_ms: int
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        request_id = str(self.request_id)

        deployment_id = str(self.deployment_id)

        status = self.status

        received_at = self.received_at.isoformat()

        latency_ms = self.latency_ms

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "request_id": request_id,
                "deployment_id": deployment_id,
                "status": status,
                "received_at": received_at,
                "latency_ms": latency_ms,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        request_id = UUID(d.pop("request_id"))

        deployment_id = UUID(d.pop("deployment_id"))

        status = d.pop("status")

        received_at = datetime.datetime.fromisoformat(d.pop("received_at"))

        latency_ms = d.pop("latency_ms")

        debug_route_latency_sample = cls(
            request_id=request_id,
            deployment_id=deployment_id,
            status=status,
            received_at=received_at,
            latency_ms=latency_ms,
        )

        debug_route_latency_sample.additional_properties = d
        return debug_route_latency_sample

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
