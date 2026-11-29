from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.route_health_canary_impact_evidence_status import (
    RouteHealthCanaryImpactEvidenceStatus,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.route_health_canary_impact_route import RouteHealthCanaryImpactRoute


T = TypeVar("T", bound="RouteHealthCanaryImpactEvidence")


@_attrs_define
class RouteHealthCanaryImpactEvidence:
    """Advisory route budget evidence sampled when a rollout decision was saved.

    Attributes:
        status (RouteHealthCanaryImpactEvidenceStatus):
        canary_deployment_id (UUID):
        minimum_requests (int):
        routes (list[RouteHealthCanaryImpactRoute]):
        stable_deployment_id (UUID | Unset):
        from_ (datetime.datetime | Unset):
        until (datetime.datetime | Unset):
    """

    status: RouteHealthCanaryImpactEvidenceStatus
    canary_deployment_id: UUID
    minimum_requests: int
    routes: list[RouteHealthCanaryImpactRoute]
    stable_deployment_id: UUID | Unset = UNSET
    from_: datetime.datetime | Unset = UNSET
    until: datetime.datetime | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status = self.status.value

        canary_deployment_id = str(self.canary_deployment_id)

        minimum_requests = self.minimum_requests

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
                "minimum_requests": minimum_requests,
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
        from ..models.route_health_canary_impact_route import (
            RouteHealthCanaryImpactRoute,
        )

        d = dict(src_dict)
        status = RouteHealthCanaryImpactEvidenceStatus(d.pop("status"))

        canary_deployment_id = UUID(d.pop("canary_deployment_id"))

        minimum_requests = d.pop("minimum_requests")

        routes = []
        _routes = d.pop("routes")
        for routes_item_data in _routes:
            routes_item = RouteHealthCanaryImpactRoute.from_dict(routes_item_data)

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

        route_health_canary_impact_evidence = cls(
            status=status,
            canary_deployment_id=canary_deployment_id,
            minimum_requests=minimum_requests,
            routes=routes,
            stable_deployment_id=stable_deployment_id,
            from_=from_,
            until=until,
        )

        route_health_canary_impact_evidence.additional_properties = d
        return route_health_canary_impact_evidence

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
