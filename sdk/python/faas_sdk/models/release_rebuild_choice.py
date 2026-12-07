from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_rebuild_choice_cache_mode import ReleaseRebuildChoiceCacheMode
from ..types import UNSET, Unset

T = TypeVar("T", bound="ReleaseRebuildChoice")


@_attrs_define
class ReleaseRebuildChoice:
    """
    Attributes:
        app (str):
        app_id (UUID):
        original_deployment_id (UUID):
        rebuild_id (UUID):
        commit_sha (str):
        cache_mode (ReleaseRebuildChoiceCacheMode):
        status (str):
        deployment_id (UUID | Unset):
        build_id (UUID | Unset):
        build_status (str | Unset):
    """

    app: str
    app_id: UUID
    original_deployment_id: UUID
    rebuild_id: UUID
    commit_sha: str
    cache_mode: ReleaseRebuildChoiceCacheMode
    status: str
    deployment_id: UUID | Unset = UNSET
    build_id: UUID | Unset = UNSET
    build_status: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app = self.app

        app_id = str(self.app_id)

        original_deployment_id = str(self.original_deployment_id)

        rebuild_id = str(self.rebuild_id)

        commit_sha = self.commit_sha

        cache_mode = self.cache_mode.value

        status = self.status

        deployment_id: str | Unset = UNSET
        if not isinstance(self.deployment_id, Unset):
            deployment_id = str(self.deployment_id)

        build_id: str | Unset = UNSET
        if not isinstance(self.build_id, Unset):
            build_id = str(self.build_id)

        build_status = self.build_status

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app": app,
                "app_id": app_id,
                "original_deployment_id": original_deployment_id,
                "rebuild_id": rebuild_id,
                "commit_sha": commit_sha,
                "cache_mode": cache_mode,
                "status": status,
            }
        )
        if deployment_id is not UNSET:
            field_dict["deployment_id"] = deployment_id
        if build_id is not UNSET:
            field_dict["build_id"] = build_id
        if build_status is not UNSET:
            field_dict["build_status"] = build_status

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        app = d.pop("app")

        app_id = UUID(d.pop("app_id"))

        original_deployment_id = UUID(d.pop("original_deployment_id"))

        rebuild_id = UUID(d.pop("rebuild_id"))

        commit_sha = d.pop("commit_sha")

        cache_mode = ReleaseRebuildChoiceCacheMode(d.pop("cache_mode"))

        status = d.pop("status")

        _deployment_id = d.pop("deployment_id", UNSET)
        deployment_id: UUID | Unset
        if isinstance(_deployment_id, Unset):
            deployment_id = UNSET
        else:
            deployment_id = UUID(_deployment_id)

        _build_id = d.pop("build_id", UNSET)
        build_id: UUID | Unset
        if isinstance(_build_id, Unset):
            build_id = UNSET
        else:
            build_id = UUID(_build_id)

        build_status = d.pop("build_status", UNSET)

        release_rebuild_choice = cls(
            app=app,
            app_id=app_id,
            original_deployment_id=original_deployment_id,
            rebuild_id=rebuild_id,
            commit_sha=commit_sha,
            cache_mode=cache_mode,
            status=status,
            deployment_id=deployment_id,
            build_id=build_id,
            build_status=build_status,
        )

        release_rebuild_choice.additional_properties = d
        return release_rebuild_choice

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
