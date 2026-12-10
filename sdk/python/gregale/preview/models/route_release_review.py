from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.route_release_review_reason import RouteReleaseReviewReason, check_route_release_review_reason
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.route_release_review_row import RouteReleaseReviewRow
    from ..models.route_traffic_release import RouteTrafficRelease


T = TypeVar("T", bound="RouteReleaseReview")


@_attrs_define
class RouteReleaseReview:
    """Advisory results for budgeted routes evaluated across one scoped release pair and settled window."""

    app_id: UUID
    scope: str
    candidate_deployment_id: UUID
    from_: datetime.datetime
    until: datetime.datetime
    releases: list[RouteTrafficRelease]
    routes: list[RouteReleaseReviewRow]
    environment_id: UUID | Unset = UNSET
    baseline_deployment_id: UUID | Unset = UNSET
    reason: RouteReleaseReviewReason | Unset = UNSET
    evidence_sha256: str | Unset = UNSET
    """Digest of the settled review evidence when it can be saved."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app_id = str(self.app_id)

        scope = self.scope

        candidate_deployment_id = str(self.candidate_deployment_id)

        from_ = self.from_.isoformat()

        until = self.until.isoformat()

        releases = []
        for releases_item_data in self.releases:
            releases_item = releases_item_data.to_dict()
            releases.append(releases_item)

        routes = []
        for routes_item_data in self.routes:
            routes_item = routes_item_data.to_dict()
            routes.append(routes_item)

        environment_id: str | Unset = UNSET
        if not isinstance(self.environment_id, Unset):
            environment_id = str(self.environment_id)

        baseline_deployment_id: str | Unset = UNSET
        if not isinstance(self.baseline_deployment_id, Unset):
            baseline_deployment_id = str(self.baseline_deployment_id)

        reason: str | Unset = UNSET
        if not isinstance(self.reason, Unset):
            reason = self.reason

        evidence_sha256 = self.evidence_sha256

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app_id": app_id,
                "scope": scope,
                "candidate_deployment_id": candidate_deployment_id,
                "from": from_,
                "until": until,
                "releases": releases,
                "routes": routes,
            }
        )
        if environment_id is not UNSET:
            field_dict["environment_id"] = environment_id
        if baseline_deployment_id is not UNSET:
            field_dict["baseline_deployment_id"] = baseline_deployment_id
        if reason is not UNSET:
            field_dict["reason"] = reason
        if evidence_sha256 is not UNSET:
            field_dict["evidence_sha256"] = evidence_sha256

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.route_release_review_row import RouteReleaseReviewRow
        from ..models.route_traffic_release import RouteTrafficRelease

        d = dict(src_dict)
        app_id = UUID(d.pop("app_id"))

        scope = d.pop("scope")

        candidate_deployment_id = UUID(d.pop("candidate_deployment_id"))

        from_ = datetime.datetime.fromisoformat(d.pop("from"))

        until = datetime.datetime.fromisoformat(d.pop("until"))

        releases = []
        _releases = d.pop("releases")
        for releases_item_data in _releases:
            releases_item = RouteTrafficRelease.from_dict(releases_item_data)

            releases.append(releases_item)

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

        _baseline_deployment_id = d.pop("baseline_deployment_id", UNSET)
        baseline_deployment_id: UUID | Unset
        if isinstance(_baseline_deployment_id, Unset):
            baseline_deployment_id = UNSET
        else:
            baseline_deployment_id = UUID(_baseline_deployment_id)

        _reason = d.pop("reason", UNSET)
        reason: RouteReleaseReviewReason | Unset
        if isinstance(_reason, Unset):
            reason = UNSET
        else:
            reason = check_route_release_review_reason(_reason)

        evidence_sha256 = d.pop("evidence_sha256", UNSET)

        route_release_review = cls(
            app_id=app_id,
            scope=scope,
            candidate_deployment_id=candidate_deployment_id,
            from_=from_,
            until=until,
            releases=releases,
            routes=routes,
            environment_id=environment_id,
            baseline_deployment_id=baseline_deployment_id,
            reason=reason,
            evidence_sha256=evidence_sha256,
        )

        route_release_review.additional_properties = d
        return route_release_review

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
