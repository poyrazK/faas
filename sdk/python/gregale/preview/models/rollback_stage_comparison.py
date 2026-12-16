from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.rollback_route_comparison import RollbackRouteComparison


T = TypeVar("T", bound="RollbackStageComparison")


@_attrs_define
class RollbackStageComparison:
    """Diagnostic comparison of the target and predecessor during a confirmed partial split."""

    route_generation: int
    observe_after: datetime.datetime
    """ Gateway confirmation that starts the observation period. """
    status: str
    """ Observed or insufficient_evidence. This status is independent of the routing decision. """
    reason: str | Unset = UNSET
    routes: list[RollbackRouteComparison] | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        route_generation = self.route_generation

        observe_after = self.observe_after.isoformat()

        status = self.status

        reason = self.reason

        routes: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.routes, Unset):
            routes = []
            for routes_item_data in self.routes:
                routes_item = routes_item_data.to_dict()
                routes.append(routes_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "route_generation": route_generation,
                "observe_after": observe_after,
                "status": status,
            }
        )
        if reason is not UNSET:
            field_dict["reason"] = reason
        if routes is not UNSET:
            field_dict["routes"] = routes

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.rollback_route_comparison import RollbackRouteComparison

        d = dict(src_dict)
        route_generation = d.pop("route_generation")

        observe_after = datetime.datetime.fromisoformat(d.pop("observe_after"))

        status = d.pop("status")

        reason = d.pop("reason", UNSET)

        _routes = d.pop("routes", UNSET)
        routes: list[RollbackRouteComparison] | Unset = UNSET
        if _routes is not UNSET:
            routes = []
            for routes_item_data in _routes:
                routes_item = RollbackRouteComparison.from_dict(routes_item_data)

                routes.append(routes_item)

        rollback_stage_comparison = cls(
            route_generation=route_generation,
            observe_after=observe_after,
            status=status,
            reason=reason,
            routes=routes,
        )

        rollback_stage_comparison.additional_properties = d
        return rollback_stage_comparison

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
