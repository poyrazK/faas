from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="ProjectPromotionPostgresWriterRelease")


@_attrs_define
class ProjectPromotionPostgresWriterRelease:
    """Deployment selected for the workload from an environment's live releases."""

    deployment_id: UUID
    release_set_id: UUID | Unset = UNSET
    commit_sha: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        deployment_id = str(self.deployment_id)

        release_set_id: str | Unset = UNSET
        if not isinstance(self.release_set_id, Unset):
            release_set_id = str(self.release_set_id)

        commit_sha = self.commit_sha

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "deployment_id": deployment_id,
            }
        )
        if release_set_id is not UNSET:
            field_dict["release_set_id"] = release_set_id
        if commit_sha is not UNSET:
            field_dict["commit_sha"] = commit_sha

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        deployment_id = UUID(d.pop("deployment_id"))

        _release_set_id = d.pop("release_set_id", UNSET)
        release_set_id: UUID | Unset
        if isinstance(_release_set_id, Unset):
            release_set_id = UNSET
        else:
            release_set_id = UUID(_release_set_id)

        commit_sha = d.pop("commit_sha", UNSET)

        project_promotion_postgres_writer_release = cls(
            deployment_id=deployment_id,
            release_set_id=release_set_id,
            commit_sha=commit_sha,
        )

        project_promotion_postgres_writer_release.additional_properties = d
        return project_promotion_postgres_writer_release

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
