from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.canary_impact_response_status import CanaryImpactResponseStatus, check_canary_impact_response_status
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.canary_impact_route import CanaryImpactRoute


T = TypeVar("T", bound="CanaryImpactResponse")


@_attrs_define
class CanaryImpactResponse:
    """Latency budget impact of an active canary compared with the stable deployment."""

    status: CanaryImpactResponseStatus
    canary_deployment_id: UUID
    budget_ms: int
    minimum_requests: int
    more_routes: bool
    routes: list[CanaryImpactRoute]
    stable_deployment_id: UUID | Unset = UNSET
    from_: datetime.datetime | Unset = UNSET
    until: datetime.datetime | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        canary_deployment_id = str(self.canary_deployment_id)

        budget_ms = self.budget_ms

        minimum_requests = self.minimum_requests

        more_routes = self.more_routes

        routes = []
        for routes_item_data in self.routes:
            routes_item = routes_item_data.to_dict()
            routes.append(routes_item)

        stable_deployment_id: str | Unset = UNSET
        if not isinstance(self.stable_deployment_id, Unset):
            stable_deployment_id = str(self.stable_deployment_id)

        from_: str | Unset = UNSET
        if not isinstance(self.from_, Unset):
            from_ = self.from_.isoformat()

        until: str | Unset = UNSET
        if not isinstance(self.until, Unset):
            until = self.until.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "canary_deployment_id": canary_deployment_id,
                "budget_ms": budget_ms,
                "minimum_requests": minimum_requests,
                "more_routes": more_routes,
                "routes": routes,
            }
        )
        if stable_deployment_id is not UNSET:
            field_dict["stable_deployment_id"] = stable_deployment_id
        if from_ is not UNSET:
            field_dict["from"] = from_
        if until is not UNSET:
            field_dict["until"] = until

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.canary_impact_route import CanaryImpactRoute

        d = dict(src_dict)
        status = check_canary_impact_response_status(d.pop("status"))

        canary_deployment_id = UUID(d.pop("canary_deployment_id"))

        budget_ms = d.pop("budget_ms")

        minimum_requests = d.pop("minimum_requests")

        more_routes = d.pop("more_routes")

        routes = []
        _routes = d.pop("routes")
        for routes_item_data in _routes:
            routes_item = CanaryImpactRoute.from_dict(routes_item_data)

            routes.append(routes_item)

        _stable_deployment_id = d.pop("stable_deployment_id", UNSET)
        stable_deployment_id: UUID | Unset
        if isinstance(_stable_deployment_id, Unset):
            stable_deployment_id = UNSET
        else:
            stable_deployment_id = UUID(_stable_deployment_id)

        _from_ = d.pop("from", UNSET)
        from_: datetime.datetime | Unset
        if isinstance(_from_, Unset):
            from_ = UNSET
        else:
            from_ = datetime.datetime.fromisoformat(_from_)

        _until = d.pop("until", UNSET)
        until: datetime.datetime | Unset
        if isinstance(_until, Unset):
            until = UNSET
        else:
            until = datetime.datetime.fromisoformat(_until)

        canary_impact_response = cls(
            status=status,
            canary_deployment_id=canary_deployment_id,
            budget_ms=budget_ms,
            minimum_requests=minimum_requests,
            more_routes=more_routes,
            routes=routes,
            stable_deployment_id=stable_deployment_id,
            from_=from_,
            until=until,
        )

        canary_impact_response.additional_properties = d
        return canary_impact_response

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
