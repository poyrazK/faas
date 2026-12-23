from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="RequestAnalyticsGroupPrevious")


@_attrs_define
class RequestAnalyticsGroupPrevious:
    """One group's counts in the previous window (compare=previous). Absent when unknown: the group was not among the
    previous window's top groups and the rest were folded into __other__. A group the previous window did not see
    reports zero.

    """

    requests: int
    error_requests: int
    error_rate_pct: float
    p95_ms: int
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        requests = self.requests

        error_requests = self.error_requests

        error_rate_pct = self.error_rate_pct

        p95_ms = self.p95_ms

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "requests": requests,
                "error_requests": error_requests,
                "error_rate_pct": error_rate_pct,
                "p95_ms": p95_ms,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        requests = d.pop("requests")

        error_requests = d.pop("error_requests")

        error_rate_pct = d.pop("error_rate_pct")

        p95_ms = d.pop("p95_ms")

        request_analytics_group_previous = cls(
            requests=requests,
            error_requests=error_requests,
            error_rate_pct=error_rate_pct,
            p95_ms=p95_ms,
        )

        request_analytics_group_previous.additional_properties = d
        return request_analytics_group_previous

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
