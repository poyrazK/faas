from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.debug_route_finding_reason import DebugRouteFindingReason, check_debug_route_finding_reason

if TYPE_CHECKING:
    from ..models.debug_route_selector import DebugRouteSelector


T = TypeVar("T", bound="DebugRouteFinding")


@_attrs_define
class DebugRouteFinding:
    """Observed route failures and their confidence classification."""

    route: DebugRouteSelector
    """An HTTP method and exact normalized telemetry path."""
    request_count: int
    server_errors: int
    reason: DebugRouteFindingReason
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        route = self.route.to_dict()

        request_count = self.request_count

        server_errors = self.server_errors

        reason: str = self.reason

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "route": route,
                "request_count": request_count,
                "server_errors": server_errors,
                "reason": reason,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.debug_route_selector import DebugRouteSelector

        d = dict(src_dict)
        route = DebugRouteSelector.from_dict(d.pop("route"))

        request_count = d.pop("request_count")

        server_errors = d.pop("server_errors")

        reason = check_debug_route_finding_reason(d.pop("reason"))

        debug_route_finding = cls(
            route=route,
            request_count=request_count,
            server_errors=server_errors,
            reason=reason,
        )

        debug_route_finding.additional_properties = d
        return debug_route_finding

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
