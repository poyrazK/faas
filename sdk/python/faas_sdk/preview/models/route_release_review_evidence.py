from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.route_release_review_row import RouteReleaseReviewRow


T = TypeVar("T", bound="RouteReleaseReviewEvidence")


@_attrs_define
class RouteReleaseReviewEvidence:
    """Versioned review results and the exact scoped release pair and window that produced them."""

    version: int
    app_id: UUID
    scope: str
    baseline_deployment_id: UUID
    candidate_deployment_id: UUID
    from_: datetime.datetime
    until: datetime.datetime
    routes: list[RouteReleaseReviewRow]
    environment_id: UUID | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        version = self.version

        app_id = str(self.app_id)

        scope = self.scope

        baseline_deployment_id = str(self.baseline_deployment_id)

        candidate_deployment_id = str(self.candidate_deployment_id)

        from_ = self.from_.isoformat()

        until = self.until.isoformat()

        routes = []
        for routes_item_data in self.routes:
            routes_item = routes_item_data.to_dict()
            routes.append(routes_item)

        environment_id: str | Unset = UNSET
        if not isinstance(self.environment_id, Unset):
            environment_id = str(self.environment_id)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "version": version,
                "app_id": app_id,
                "scope": scope,
                "baseline_deployment_id": baseline_deployment_id,
                "candidate_deployment_id": candidate_deployment_id,
                "from": from_,
                "until": until,
                "routes": routes,
            }
        )
        if environment_id is not UNSET:
            field_dict["environment_id"] = environment_id

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.route_release_review_row import RouteReleaseReviewRow

        d = dict(src_dict)
        version = d.pop("version")

        app_id = UUID(d.pop("app_id"))

        scope = d.pop("scope")

        baseline_deployment_id = UUID(d.pop("baseline_deployment_id"))

        candidate_deployment_id = UUID(d.pop("candidate_deployment_id"))

        from_ = datetime.datetime.fromisoformat(d.pop("from"))

        until = datetime.datetime.fromisoformat(d.pop("until"))

        routes = []
        _routes = d.pop("routes")
        for routes_item_data in _routes:
            routes_item = RouteReleaseReviewRow.from_dict(routes_item_data)

            routes.append(routes_item)

        _environment_id = d.pop("environment_id", UNSET)
        environment_id: UUID | Unset
        if isinstance(_environment_id, Unset):
            environment_id = UNSET
        else:
            environment_id = UUID(_environment_id)

        route_release_review_evidence = cls(
            version=version,
            app_id=app_id,
            scope=scope,
            baseline_deployment_id=baseline_deployment_id,
            candidate_deployment_id=candidate_deployment_id,
            from_=from_,
            until=until,
            routes=routes,
            environment_id=environment_id,
        )

        route_release_review_evidence.additional_properties = d
        return route_release_review_evidence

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
