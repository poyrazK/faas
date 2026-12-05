from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.route_traffic_release_marker_kind import (
    RouteTrafficReleaseMarkerKind,
    check_route_traffic_release_marker_kind,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="RouteTrafficRelease")


@_attrs_define
class RouteTrafficRelease:
    """A deployment release marker with its configured traffic weight when the deployment is live."""

    deployment_id: UUID
    status: str
    marker_at: datetime.datetime
    marker_kind: RouteTrafficReleaseMarkerKind
    revision: int | Unset = UNSET
    commit_sha: str | Unset = UNSET
    traffic_percent: int | Unset = UNSET
    """Current configured weight for a live release."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        deployment_id = str(self.deployment_id)

        status = self.status

        marker_at = self.marker_at.isoformat()

        marker_kind: str = self.marker_kind

        revision = self.revision

        commit_sha = self.commit_sha

        traffic_percent = self.traffic_percent

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "deployment_id": deployment_id,
                "status": status,
                "marker_at": marker_at,
                "marker_kind": marker_kind,
            }
        )
        if revision is not UNSET:
            field_dict["revision"] = revision
        if commit_sha is not UNSET:
            field_dict["commit_sha"] = commit_sha
        if traffic_percent is not UNSET:
            field_dict["traffic_percent"] = traffic_percent

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        deployment_id = UUID(d.pop("deployment_id"))

        status = d.pop("status")

        marker_at = datetime.datetime.fromisoformat(d.pop("marker_at"))

        marker_kind = check_route_traffic_release_marker_kind(d.pop("marker_kind"))

        revision = d.pop("revision", UNSET)

        commit_sha = d.pop("commit_sha", UNSET)

        traffic_percent = d.pop("traffic_percent", UNSET)

        route_traffic_release = cls(
            deployment_id=deployment_id,
            status=status,
            marker_at=marker_at,
            marker_kind=marker_kind,
            revision=revision,
            commit_sha=commit_sha,
            traffic_percent=traffic_percent,
        )

        route_traffic_release.additional_properties = d
        return route_traffic_release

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
