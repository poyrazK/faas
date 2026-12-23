from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="ProjectReleaseActivation")


@_attrs_define
class ProjectReleaseActivation:
    """A committed switch of the project release graph."""

    id: UUID
    release_id: UUID
    recorded_at: datetime.datetime
    previous_release_id: UUID | Unset = UNSET
    rollback_source_release_id: UUID | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        release_id = str(self.release_id)

        recorded_at = self.recorded_at.isoformat()

        previous_release_id: str | Unset = UNSET
        if not isinstance(self.previous_release_id, Unset):
            previous_release_id = str(self.previous_release_id)

        rollback_source_release_id: str | Unset = UNSET
        if not isinstance(self.rollback_source_release_id, Unset):
            rollback_source_release_id = str(self.rollback_source_release_id)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "release_id": release_id,
                "recorded_at": recorded_at,
            }
        )
        if previous_release_id is not UNSET:
            field_dict["previous_release_id"] = previous_release_id
        if rollback_source_release_id is not UNSET:
            field_dict["rollback_source_release_id"] = rollback_source_release_id

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        id = UUID(d.pop("id"))

        release_id = UUID(d.pop("release_id"))

        recorded_at = datetime.datetime.fromisoformat(d.pop("recorded_at"))

        _previous_release_id = d.pop("previous_release_id", UNSET)
        previous_release_id: UUID | Unset
        if isinstance(_previous_release_id, Unset):
            previous_release_id = UNSET
        else:
            previous_release_id = UUID(_previous_release_id)

        _rollback_source_release_id = d.pop("rollback_source_release_id", UNSET)
        rollback_source_release_id: UUID | Unset
        if isinstance(_rollback_source_release_id, Unset):
            rollback_source_release_id = UNSET
        else:
            rollback_source_release_id = UUID(_rollback_source_release_id)

        project_release_activation = cls(
            id=id,
            release_id=release_id,
            recorded_at=recorded_at,
            previous_release_id=previous_release_id,
            rollback_source_release_id=rollback_source_release_id,
        )

        project_release_activation.additional_properties = d
        return project_release_activation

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
