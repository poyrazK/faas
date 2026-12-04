from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.regression_impact_response import RegressionImpactResponse
    from ..models.slow_route import SlowRoute


T = TypeVar("T", bound="SlowRoutesResponse")


@_attrs_define
class SlowRoutesResponse:
    """Routes across a workspace ranked by requests over the latency budget."""

    from_: datetime.datetime
    until: datetime.datetime
    window_clamped: bool
    budget_ms: int
    ingestion_pending: bool
    sample_truncated: bool
    more_routes: bool
    represented_requests: int
    routes: list[SlowRoute]
    regression_impact: RegressionImpactResponse | Unset = UNSET
    """Routes affected by a latency regression and how many requests went over budget."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        from_ = self.from_.isoformat()

        until = self.until.isoformat()

        window_clamped = self.window_clamped

        budget_ms = self.budget_ms

        ingestion_pending = self.ingestion_pending

        sample_truncated = self.sample_truncated

        more_routes = self.more_routes

        represented_requests = self.represented_requests

        routes = []
        for routes_item_data in self.routes:
            routes_item = routes_item_data.to_dict()
            routes.append(routes_item)

        regression_impact: dict[str, Any] | Unset = UNSET
        if not isinstance(self.regression_impact, Unset):
            regression_impact = self.regression_impact.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "from": from_,
                "until": until,
                "window_clamped": window_clamped,
                "budget_ms": budget_ms,
                "ingestion_pending": ingestion_pending,
                "sample_truncated": sample_truncated,
                "more_routes": more_routes,
                "represented_requests": represented_requests,
                "routes": routes,
            }
        )
        if regression_impact is not UNSET:
            field_dict["regression_impact"] = regression_impact

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.regression_impact_response import RegressionImpactResponse
        from ..models.slow_route import SlowRoute

        d = dict(src_dict)
        from_ = datetime.datetime.fromisoformat(d.pop("from"))

        until = datetime.datetime.fromisoformat(d.pop("until"))

        window_clamped = d.pop("window_clamped")

        budget_ms = d.pop("budget_ms")

        ingestion_pending = d.pop("ingestion_pending")

        sample_truncated = d.pop("sample_truncated")

        more_routes = d.pop("more_routes")

        represented_requests = d.pop("represented_requests")

        routes = []
        _routes = d.pop("routes")
        for routes_item_data in _routes:
            routes_item = SlowRoute.from_dict(routes_item_data)

            routes.append(routes_item)

        _regression_impact = d.pop("regression_impact", UNSET)
        regression_impact: RegressionImpactResponse | Unset
        if isinstance(_regression_impact, Unset):
            regression_impact = UNSET
        else:
            regression_impact = RegressionImpactResponse.from_dict(_regression_impact)

        slow_routes_response = cls(
            from_=from_,
            until=until,
            window_clamped=window_clamped,
            budget_ms=budget_ms,
            ingestion_pending=ingestion_pending,
            sample_truncated=sample_truncated,
            more_routes=more_routes,
            represented_requests=represented_requests,
            routes=routes,
            regression_impact=regression_impact,
        )

        slow_routes_response.additional_properties = d
        return slow_routes_response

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
