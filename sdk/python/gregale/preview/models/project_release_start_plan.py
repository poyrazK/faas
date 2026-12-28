from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.project_release_start_app import ProjectReleaseStartApp
    from ..models.project_release_start_blocker import ProjectReleaseStartBlocker


T = TypeVar("T", bound="ProjectReleaseStartPlan")


@_attrs_define
class ProjectReleaseStartPlan:
    """Preview of a project's first production release set. It names variables and secrets, never their values."""

    project_slug: str
    environment: str
    ready: bool
    """True when nothing blocks the start."""
    plan_hash: str
    """Send it back to start exactly this plan."""
    ttl_seconds: int
    """How long a replaced release stays available."""
    apps: list[ProjectReleaseStartApp]
    blockers: list[ProjectReleaseStartBlocker]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        project_slug = self.project_slug

        environment = self.environment

        ready = self.ready

        plan_hash = self.plan_hash

        ttl_seconds = self.ttl_seconds

        apps = []
        for apps_item_data in self.apps:
            apps_item = apps_item_data.to_dict()
            apps.append(apps_item)

        blockers = []
        for blockers_item_data in self.blockers:
            blockers_item = blockers_item_data.to_dict()
            blockers.append(blockers_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "project_slug": project_slug,
                "environment": environment,
                "ready": ready,
                "plan_hash": plan_hash,
                "ttl_seconds": ttl_seconds,
                "apps": apps,
                "blockers": blockers,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_release_start_app import ProjectReleaseStartApp
        from ..models.project_release_start_blocker import ProjectReleaseStartBlocker

        d = dict(src_dict)
        project_slug = d.pop("project_slug")

        environment = d.pop("environment")

        ready = d.pop("ready")

        plan_hash = d.pop("plan_hash")

        ttl_seconds = d.pop("ttl_seconds")

        apps = []
        _apps = d.pop("apps")
        for apps_item_data in _apps:
            apps_item = ProjectReleaseStartApp.from_dict(apps_item_data)

            apps.append(apps_item)

        blockers = []
        _blockers = d.pop("blockers")
        for blockers_item_data in _blockers:
            blockers_item = ProjectReleaseStartBlocker.from_dict(blockers_item_data)

            blockers.append(blockers_item)

        project_release_start_plan = cls(
            project_slug=project_slug,
            environment=environment,
            ready=ready,
            plan_hash=plan_hash,
            ttl_seconds=ttl_seconds,
            apps=apps,
            blockers=blockers,
        )

        project_release_start_plan.additional_properties = d
        return project_release_start_plan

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
