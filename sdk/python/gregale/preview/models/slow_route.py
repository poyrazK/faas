from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.slow_route_method import SlowRouteMethod, check_slow_route_method

T = TypeVar("T", bound="SlowRoute")


@_attrs_define
class SlowRoute:
    """One route and its requests over the latency budget."""

    app: str
    route: str
    method: SlowRouteMethod
    requests: int
    over_budget: int
    breach_rate_pct: float
    over_budget_after_wake: int
    over_budget_unknown: int
    """Over-budget requests without reliable execution-path evidence."""
    observed_wakes: int
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app = self.app

        route = self.route

        method: str = self.method

        requests = self.requests

        over_budget = self.over_budget

        breach_rate_pct = self.breach_rate_pct

        over_budget_after_wake = self.over_budget_after_wake

        over_budget_unknown = self.over_budget_unknown

        observed_wakes = self.observed_wakes

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app": app,
                "route": route,
                "method": method,
                "requests": requests,
                "over_budget": over_budget,
                "breach_rate_pct": breach_rate_pct,
                "over_budget_after_wake": over_budget_after_wake,
                "over_budget_unknown": over_budget_unknown,
                "observed_wakes": observed_wakes,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        app = d.pop("app")

        route = d.pop("route")

        method = check_slow_route_method(d.pop("method"))

        requests = d.pop("requests")

        over_budget = d.pop("over_budget")

        breach_rate_pct = d.pop("breach_rate_pct")

        over_budget_after_wake = d.pop("over_budget_after_wake")

        over_budget_unknown = d.pop("over_budget_unknown")

        observed_wakes = d.pop("observed_wakes")

        slow_route = cls(
            app=app,
            route=route,
            method=method,
            requests=requests,
            over_budget=over_budget,
            breach_rate_pct=breach_rate_pct,
            over_budget_after_wake=over_budget_after_wake,
            over_budget_unknown=over_budget_unknown,
            observed_wakes=observed_wakes,
        )

        slow_route.additional_properties = d
        return slow_route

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
