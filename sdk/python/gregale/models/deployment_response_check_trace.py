from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="DeploymentResponseCheckTrace")


@_attrs_define
class DeploymentResponseCheckTrace:
    """Gateway evidence for an explicitly traced preview check."""

    request_id: str
    trace_id: str
    finished_at: datetime.datetime
    latency_ms: int
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        request_id = self.request_id

        trace_id = self.trace_id

        finished_at = self.finished_at.isoformat()

        latency_ms = self.latency_ms

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "request_id": request_id,
                "trace_id": trace_id,
                "finished_at": finished_at,
                "latency_ms": latency_ms,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        request_id = d.pop("request_id")

        trace_id = d.pop("trace_id")

        finished_at = datetime.datetime.fromisoformat(d.pop("finished_at"))

        latency_ms = d.pop("latency_ms")

        deployment_response_check_trace = cls(
            request_id=request_id,
            trace_id=trace_id,
            finished_at=finished_at,
            latency_ms=latency_ms,
        )

        deployment_response_check_trace.additional_properties = d
        return deployment_response_check_trace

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
