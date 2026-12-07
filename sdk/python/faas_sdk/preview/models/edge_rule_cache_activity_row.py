from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.edge_rule_cache_wake_reasons import EdgeRuleCacheWakeReasons


T = TypeVar("T", bound="EdgeRuleCacheActivityRow")


@_attrs_define
class EdgeRuleCacheActivityRow:
    """Cache outcomes, origin requests, and app wakes attributed to a single cache rule."""

    rule_id: str
    edge_responses: int
    origin_requests: int
    """Requests dispatched to the app, including retries and background refreshes."""
    refresh_wakes: int
    """Background refresh admissions with a scheduler wake ID."""
    bypass_credentials: int
    bypass_request: int
    eligible_gets: int | Unset = UNSET
    """Public GET requests eligible for this cache rule."""
    route_wakes: int | Unset = UNSET
    """App wakes admitted by eligible GET requests."""
    route_wake_reasons: EdgeRuleCacheWakeReasons | Unset = UNSET
    """Sampled reasons for eligible GET requests that admitted a wake."""
    wake_refilled: int | Unset = UNSET
    """Responses stored after a normal app wake."""
    wake_refill_skipped: int | Unset = UNSET
    """Refill opportunities that left the existing cache entry as it was."""
    wake_refill_origin_requests: int | Unset = UNSET
    """Origin GETs attempted by refill after a wake."""
    wake_refill_used: int | Unset = UNSET
    """Distinct refilled responses observed serving a visitor while fresh."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        rule_id = self.rule_id

        edge_responses = self.edge_responses

        origin_requests = self.origin_requests

        refresh_wakes = self.refresh_wakes

        bypass_credentials = self.bypass_credentials

        bypass_request = self.bypass_request

        eligible_gets = self.eligible_gets

        route_wakes = self.route_wakes

        route_wake_reasons: dict[str, Any] | Unset = UNSET
        if not isinstance(self.route_wake_reasons, Unset):
            route_wake_reasons = self.route_wake_reasons.to_dict()

        wake_refilled = self.wake_refilled

        wake_refill_skipped = self.wake_refill_skipped

        wake_refill_origin_requests = self.wake_refill_origin_requests

        wake_refill_used = self.wake_refill_used

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "rule_id": rule_id,
                "edge_responses": edge_responses,
                "origin_requests": origin_requests,
                "refresh_wakes": refresh_wakes,
                "bypass_credentials": bypass_credentials,
                "bypass_request": bypass_request,
            }
        )
        if eligible_gets is not UNSET:
            field_dict["eligible_gets"] = eligible_gets
        if route_wakes is not UNSET:
            field_dict["route_wakes"] = route_wakes
        if route_wake_reasons is not UNSET:
            field_dict["route_wake_reasons"] = route_wake_reasons
        if wake_refilled is not UNSET:
            field_dict["wake_refilled"] = wake_refilled
        if wake_refill_skipped is not UNSET:
            field_dict["wake_refill_skipped"] = wake_refill_skipped
        if wake_refill_origin_requests is not UNSET:
            field_dict["wake_refill_origin_requests"] = wake_refill_origin_requests
        if wake_refill_used is not UNSET:
            field_dict["wake_refill_used"] = wake_refill_used

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.edge_rule_cache_wake_reasons import EdgeRuleCacheWakeReasons

        d = dict(src_dict)
        rule_id = d.pop("rule_id")

        edge_responses = d.pop("edge_responses")

        origin_requests = d.pop("origin_requests")

        refresh_wakes = d.pop("refresh_wakes")

        bypass_credentials = d.pop("bypass_credentials")

        bypass_request = d.pop("bypass_request")

        eligible_gets = d.pop("eligible_gets", UNSET)

        route_wakes = d.pop("route_wakes", UNSET)

        _route_wake_reasons = d.pop("route_wake_reasons", UNSET)
        route_wake_reasons: EdgeRuleCacheWakeReasons | Unset
        if isinstance(_route_wake_reasons, Unset):
            route_wake_reasons = UNSET
        else:
            route_wake_reasons = EdgeRuleCacheWakeReasons.from_dict(_route_wake_reasons)

        wake_refilled = d.pop("wake_refilled", UNSET)

        wake_refill_skipped = d.pop("wake_refill_skipped", UNSET)

        wake_refill_origin_requests = d.pop("wake_refill_origin_requests", UNSET)

        wake_refill_used = d.pop("wake_refill_used", UNSET)

        edge_rule_cache_activity_row = cls(
            rule_id=rule_id,
            edge_responses=edge_responses,
            origin_requests=origin_requests,
            refresh_wakes=refresh_wakes,
            bypass_credentials=bypass_credentials,
            bypass_request=bypass_request,
            eligible_gets=eligible_gets,
            route_wakes=route_wakes,
            route_wake_reasons=route_wake_reasons,
            wake_refilled=wake_refilled,
            wake_refill_skipped=wake_refill_skipped,
            wake_refill_origin_requests=wake_refill_origin_requests,
            wake_refill_used=wake_refill_used,
        )

        edge_rule_cache_activity_row.additional_properties = d
        return edge_rule_cache_activity_row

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
