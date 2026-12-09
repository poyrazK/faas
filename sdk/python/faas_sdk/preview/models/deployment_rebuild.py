from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.deployment_rebuild_build_cache_status import (
    DeploymentRebuildBuildCacheStatus,
    check_deployment_rebuild_build_cache_status,
)
from ..models.deployment_rebuild_cache_mode import DeploymentRebuildCacheMode, check_deployment_rebuild_cache_mode
from ..models.deployment_rebuild_status import DeploymentRebuildStatus, check_deployment_rebuild_status
from ..models.deployment_rebuild_traffic_percent import (
    DeploymentRebuildTrafficPercent,
    check_deployment_rebuild_traffic_percent,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="DeploymentRebuild")


@_attrs_define
class DeploymentRebuild:
    """A reviewed or accepted rebuild with its original source and staged deployment."""

    id: UUID
    """Reuse this receipt ID after an interrupted apply."""
    original_deployment_id: UUID
    app: str
    repository: str
    commit_sha: str
    source_root: str
    """Empty for repository root."""
    cache_mode: DeploymentRebuildCacheMode
    status: DeploymentRebuildStatus
    expires_at: datetime.datetime
    """Time by which a new submission must start."""
    probe_path: str
    """HTTP GET path used for exact-release staging."""
    predecessor_deployment_id: UUID
    policy_revision: int
    required_checks: list[str]
    traffic_percent: DeploymentRebuildTrafficPercent
    """Traffic this operation assigns to the new deployment."""
    browser_check_spec: str | Unset = UNSET
    deployment_id: UUID | Unset = UNSET
    deployment_status: str | Unset = UNSET
    build_id: UUID | Unset = UNSET
    build_status: str | Unset = UNSET
    build_cache_status: DeploymentRebuildBuildCacheStatus | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        original_deployment_id = str(self.original_deployment_id)

        app = self.app

        repository = self.repository

        commit_sha = self.commit_sha

        source_root = self.source_root

        cache_mode: str = self.cache_mode

        status: str = self.status

        expires_at = self.expires_at.isoformat()

        probe_path = self.probe_path

        predecessor_deployment_id = str(self.predecessor_deployment_id)

        policy_revision = self.policy_revision

        required_checks = self.required_checks

        traffic_percent: int = self.traffic_percent

        browser_check_spec = self.browser_check_spec

        deployment_id: str | Unset = UNSET
        if not isinstance(self.deployment_id, Unset):
            deployment_id = str(self.deployment_id)

        deployment_status = self.deployment_status

        build_id: str | Unset = UNSET
        if not isinstance(self.build_id, Unset):
            build_id = str(self.build_id)

        build_status = self.build_status

        build_cache_status: str | Unset = UNSET
        if not isinstance(self.build_cache_status, Unset):
            build_cache_status = self.build_cache_status

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "original_deployment_id": original_deployment_id,
                "app": app,
                "repository": repository,
                "commit_sha": commit_sha,
                "source_root": source_root,
                "cache_mode": cache_mode,
                "status": status,
                "expires_at": expires_at,
                "probe_path": probe_path,
                "predecessor_deployment_id": predecessor_deployment_id,
                "policy_revision": policy_revision,
                "required_checks": required_checks,
                "traffic_percent": traffic_percent,
            }
        )
        if browser_check_spec is not UNSET:
            field_dict["browser_check_spec"] = browser_check_spec
        if deployment_id is not UNSET:
            field_dict["deployment_id"] = deployment_id
        if deployment_status is not UNSET:
            field_dict["deployment_status"] = deployment_status
        if build_id is not UNSET:
            field_dict["build_id"] = build_id
        if build_status is not UNSET:
            field_dict["build_status"] = build_status
        if build_cache_status is not UNSET:
            field_dict["build_cache_status"] = build_cache_status

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        id = UUID(d.pop("id"))

        original_deployment_id = UUID(d.pop("original_deployment_id"))

        app = d.pop("app")

        repository = d.pop("repository")

        commit_sha = d.pop("commit_sha")

        source_root = d.pop("source_root")

        cache_mode = check_deployment_rebuild_cache_mode(d.pop("cache_mode"))

        status = check_deployment_rebuild_status(d.pop("status"))

        expires_at = datetime.datetime.fromisoformat(d.pop("expires_at"))

        probe_path = d.pop("probe_path")

        predecessor_deployment_id = UUID(d.pop("predecessor_deployment_id"))

        policy_revision = d.pop("policy_revision")

        required_checks = cast(list[str], d.pop("required_checks"))

        traffic_percent = check_deployment_rebuild_traffic_percent(d.pop("traffic_percent"))

        browser_check_spec = d.pop("browser_check_spec", UNSET)

        _deployment_id = d.pop("deployment_id", UNSET)
        deployment_id: UUID | Unset
        if isinstance(_deployment_id, Unset):
            deployment_id = UNSET
        else:
            deployment_id = UUID(_deployment_id)

        deployment_status = d.pop("deployment_status", UNSET)

        _build_id = d.pop("build_id", UNSET)
        build_id: UUID | Unset
        if isinstance(_build_id, Unset):
            build_id = UNSET
        else:
            build_id = UUID(_build_id)

        build_status = d.pop("build_status", UNSET)

        _build_cache_status = d.pop("build_cache_status", UNSET)
        build_cache_status: DeploymentRebuildBuildCacheStatus | Unset
        if isinstance(_build_cache_status, Unset):
            build_cache_status = UNSET
        else:
            build_cache_status = check_deployment_rebuild_build_cache_status(_build_cache_status)

        deployment_rebuild = cls(
            id=id,
            original_deployment_id=original_deployment_id,
            app=app,
            repository=repository,
            commit_sha=commit_sha,
            source_root=source_root,
            cache_mode=cache_mode,
            status=status,
            expires_at=expires_at,
            probe_path=probe_path,
            predecessor_deployment_id=predecessor_deployment_id,
            policy_revision=policy_revision,
            required_checks=required_checks,
            traffic_percent=traffic_percent,
            browser_check_spec=browser_check_spec,
            deployment_id=deployment_id,
            deployment_status=deployment_status,
            build_id=build_id,
            build_status=build_status,
            build_cache_status=build_cache_status,
        )

        deployment_rebuild.additional_properties = d
        return deployment_rebuild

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
