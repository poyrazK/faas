from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.route_health_canary_impact_route_status import (
    RouteHealthCanaryImpactRouteStatus,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.canary_impact_range import CanaryImpactRange


T = TypeVar("T", bound="RouteHealthCanaryImpactRoute")


@_attrs_define
class RouteHealthCanaryImpactRoute:
    """
    Attributes:
        method (str):
        path (str):
        budget_ms (int):
        status (RouteHealthCanaryImpactRouteStatus):
        observed_canary_requests (int):
        matched_canary_requests (int):
        matched_stable_requests (int):
        matched_minute_offsets (list[int]):
        expected (CanaryImpactRange | Unset):
        impact (CanaryImpactRange | Unset):
    """

    method: str
    path: str
    budget_ms: int
    status: RouteHealthCanaryImpactRouteStatus
    observed_canary_requests: int
    matched_canary_requests: int
    matched_stable_requests: int
    matched_minute_offsets: list[int]
    expected: CanaryImpactRange | Unset = UNSET
    impact: CanaryImpactRange | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        method = self.method

        path = self.path

        budget_ms = self.budget_ms

        status = self.status.value

        observed_canary_requests = self.observed_canary_requests

        matched_canary_requests = self.matched_canary_requests

        matched_stable_requests = self.matched_stable_requests

        matched_minute_offsets = self.matched_minute_offsets

        expected: dict[str, Any] | Unset = UNSET
        if not isinstance(self.expected, Unset):
            expected = self.expected.to_dict()

        impact: dict[str, Any] | Unset = UNSET
        if not isinstance(self.impact, Unset):
            impact = self.impact.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "method": method,
                "path": path,
                "budget_ms": budget_ms,
                "status": status,
                "observed_canary_requests": observed_canary_requests,
                "matched_canary_requests": matched_canary_requests,
                "matched_stable_requests": matched_stable_requests,
                "matched_minute_offsets": matched_minute_offsets,
            }
        )
        if expected is not UNSET:
            field_dict["expected"] = expected
        if impact is not UNSET:
            field_dict["impact"] = impact

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.canary_impact_range import CanaryImpactRange

        d = dict(src_dict)
        method = d.pop("method")

        path = d.pop("path")

        budget_ms = d.pop("budget_ms")

        status = RouteHealthCanaryImpactRouteStatus(d.pop("status"))

        observed_canary_requests = d.pop("observed_canary_requests")

        matched_canary_requests = d.pop("matched_canary_requests")

        matched_stable_requests = d.pop("matched_stable_requests")

        matched_minute_offsets = cast(list[int], d.pop("matched_minute_offsets"))

        _expected = d.pop("expected", UNSET)
        expected: CanaryImpactRange | Unset
        if isinstance(_expected, Unset):
            expected = UNSET
        else:
            expected = CanaryImpactRange.from_dict(_expected)

        _impact = d.pop("impact", UNSET)
        impact: CanaryImpactRange | Unset
        if isinstance(_impact, Unset):
            impact = UNSET
        else:
            impact = CanaryImpactRange.from_dict(_impact)

        route_health_canary_impact_route = cls(
            method=method,
            path=path,
            budget_ms=budget_ms,
            status=status,
            observed_canary_requests=observed_canary_requests,
            matched_canary_requests=matched_canary_requests,
            matched_stable_requests=matched_stable_requests,
            matched_minute_offsets=matched_minute_offsets,
            expected=expected,
            impact=impact,
        )

        route_health_canary_impact_route.additional_properties = d
        return route_health_canary_impact_route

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
