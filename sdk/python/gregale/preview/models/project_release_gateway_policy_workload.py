from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_diff_route_policy import ReleaseDiffRoutePolicy


T = TypeVar("T", bound="ProjectReleaseGatewayPolicyWorkload")


@_attrs_define
class ProjectReleaseGatewayPolicyWorkload:
    """Gateway policy versions and observed rule changes for one application workload."""

    app_id: UUID
    app_slug: str
    diff: ReleaseDiffRoutePolicy
    """A redacted comparison of the app-owned gateway rules captured for the selected deployments."""
    baseline_version: int | Unset = UNSET
    target_version: int | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app_id = str(self.app_id)

        app_slug = self.app_slug

        diff = self.diff.to_dict()

        baseline_version = self.baseline_version

        target_version = self.target_version

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app_id": app_id,
                "app_slug": app_slug,
                "diff": diff,
            }
        )
        if baseline_version is not UNSET:
            field_dict["baseline_version"] = baseline_version
        if target_version is not UNSET:
            field_dict["target_version"] = target_version

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_diff_route_policy import ReleaseDiffRoutePolicy

        d = dict(src_dict)
        app_id = UUID(d.pop("app_id"))

        app_slug = d.pop("app_slug")

        diff = ReleaseDiffRoutePolicy.from_dict(d.pop("diff"))

        baseline_version = d.pop("baseline_version", UNSET)

        target_version = d.pop("target_version", UNSET)

        project_release_gateway_policy_workload = cls(
            app_id=app_id,
            app_slug=app_slug,
            diff=diff,
            baseline_version=baseline_version,
            target_version=target_version,
        )

        project_release_gateway_policy_workload.additional_properties = d
        return project_release_gateway_policy_workload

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
