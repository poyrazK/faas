from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.canary_impact_route_method import CanaryImpactRouteMethod, check_canary_impact_route_method
from ..models.canary_impact_route_status import CanaryImpactRouteStatus, check_canary_impact_route_status
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.canary_impact_range import CanaryImpactRange
    from ..models.execution_path_history_stats import ExecutionPathHistoryStats


T = TypeVar("T", bound="CanaryImpactRoute")


@_attrs_define
class CanaryImpactRoute:
    """Estimated latency budget breaches the canary added on one route."""

    route: str
    method: CanaryImpactRouteMethod
    status: CanaryImpactRouteStatus
    observed_canary_requests: int
    """Requests before restricting to minutes with traffic on both sides."""
    canary: ExecutionPathHistoryStats
    """Request counts and latency for one execution path over a window."""
    stable: ExecutionPathHistoryStats
    """Request counts and latency for one execution path over a window."""
    matched_minutes: list[datetime.datetime]
    expected: CanaryImpactRange | Unset = UNSET
    """The settled minutes a canary comparison covers."""
    impact: CanaryImpactRange | Unset = UNSET
    """The settled minutes a canary comparison covers."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        route = self.route

        method: str = self.method

        status: str = self.status

        observed_canary_requests = self.observed_canary_requests

        canary = self.canary.to_dict()

        stable = self.stable.to_dict()

        matched_minutes = []
        for matched_minutes_item_data in self.matched_minutes:
            matched_minutes_item = matched_minutes_item_data.isoformat()
            matched_minutes.append(matched_minutes_item)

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
                "route": route,
                "method": method,
                "status": status,
                "observed_canary_requests": observed_canary_requests,
                "canary": canary,
                "stable": stable,
                "matched_minutes": matched_minutes,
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
        from ..models.execution_path_history_stats import ExecutionPathHistoryStats

        d = dict(src_dict)
        route = d.pop("route")

        method = check_canary_impact_route_method(d.pop("method"))

        status = check_canary_impact_route_status(d.pop("status"))

        observed_canary_requests = d.pop("observed_canary_requests")

        canary = ExecutionPathHistoryStats.from_dict(d.pop("canary"))

        stable = ExecutionPathHistoryStats.from_dict(d.pop("stable"))

        matched_minutes = []
        _matched_minutes = d.pop("matched_minutes")
        for matched_minutes_item_data in _matched_minutes:
            matched_minutes_item = datetime.datetime.fromisoformat(matched_minutes_item_data)

            matched_minutes.append(matched_minutes_item)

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

        canary_impact_route = cls(
            route=route,
            method=method,
            status=status,
            observed_canary_requests=observed_canary_requests,
            canary=canary,
            stable=stable,
            matched_minutes=matched_minutes,
            expected=expected,
            impact=impact,
        )

        canary_impact_route.additional_properties = d
        return canary_impact_route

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
