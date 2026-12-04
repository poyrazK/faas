from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.route_release_review_window_status import (
    RouteReleaseReviewWindowStatus,
    check_route_release_review_window_status,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="RouteReleaseReviewWindow")


@_attrs_define
class RouteReleaseReviewWindow:
    """Scoped candidate and readiness of the closed canary comparison."""

    app_id: UUID
    scope: str
    candidate_deployment_id: UUID
    status: RouteReleaseReviewWindowStatus
    environment_id: UUID | Unset = UNSET
    baseline_deployment_id: UUID | Unset = UNSET
    """Unique baseline when ready."""
    from_: datetime.datetime | Unset = UNSET
    """Inclusive start of the selected canary window when ready."""
    until: datetime.datetime | Unset = UNSET
    """Exclusive end of the selected canary window when ready."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app_id = str(self.app_id)

        scope = self.scope

        candidate_deployment_id = str(self.candidate_deployment_id)

        status: str = self.status

        environment_id: str | Unset = UNSET
        if not isinstance(self.environment_id, Unset):
            environment_id = str(self.environment_id)

        baseline_deployment_id: str | Unset = UNSET
        if not isinstance(self.baseline_deployment_id, Unset):
            baseline_deployment_id = str(self.baseline_deployment_id)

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
                "app_id": app_id,
                "scope": scope,
                "candidate_deployment_id": candidate_deployment_id,
                "status": status,
            }
        )
        if environment_id is not UNSET:
            field_dict["environment_id"] = environment_id
        if baseline_deployment_id is not UNSET:
            field_dict["baseline_deployment_id"] = baseline_deployment_id
        if from_ is not UNSET:
            field_dict["from"] = from_
        if until is not UNSET:
            field_dict["until"] = until

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        app_id = UUID(d.pop("app_id"))

        scope = d.pop("scope")

        candidate_deployment_id = UUID(d.pop("candidate_deployment_id"))

        status = check_route_release_review_window_status(d.pop("status"))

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

        route_release_review_window = cls(
            app_id=app_id,
            scope=scope,
            candidate_deployment_id=candidate_deployment_id,
            status=status,
            environment_id=environment_id,
            baseline_deployment_id=baseline_deployment_id,
            from_=from_,
            until=until,
        )

        route_release_review_window.additional_properties = d
        return route_release_review_window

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
