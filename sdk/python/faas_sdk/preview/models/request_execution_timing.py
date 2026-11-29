from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="RequestExecutionTiming")


@_attrs_define
class RequestExecutionTiming:
    """Weighted p95 and coverage for requests with this measured stage."""

    p95_ms: int
    measured_requests: int
    example_request_id: UUID
    """ Retained request row with a measured duration nearest this stage p95. """
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        p95_ms = self.p95_ms

        measured_requests = self.measured_requests

        example_request_id = str(self.example_request_id)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "p95_ms": p95_ms,
                "measured_requests": measured_requests,
                "example_request_id": example_request_id,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        p95_ms = d.pop("p95_ms")

        measured_requests = d.pop("measured_requests")

        example_request_id = UUID(d.pop("example_request_id"))

        request_execution_timing = cls(
            p95_ms=p95_ms,
            measured_requests=measured_requests,
            example_request_id=example_request_id,
        )

        request_execution_timing.additional_properties = d
        return request_execution_timing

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
