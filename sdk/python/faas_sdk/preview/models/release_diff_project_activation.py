from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="ReleaseDiffProjectActivation")


@_attrs_define
class ReleaseDiffProjectActivation:
    """A committed switch of the default project release graph for the target workload."""

    id: UUID
    release_id: UUID
    environment: str
    previous_release_id: UUID | Unset = UNSET
    previous_deployment_id: UUID | Unset = UNSET
    previous_activation_id: UUID | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        release_id = str(self.release_id)

        environment = self.environment

        previous_release_id: str | Unset = UNSET
        if not isinstance(self.previous_release_id, Unset):
            previous_release_id = str(self.previous_release_id)

        previous_deployment_id: str | Unset = UNSET
        if not isinstance(self.previous_deployment_id, Unset):
            previous_deployment_id = str(self.previous_deployment_id)

        previous_activation_id: str | Unset = UNSET
        if not isinstance(self.previous_activation_id, Unset):
            previous_activation_id = str(self.previous_activation_id)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "release_id": release_id,
                "environment": environment,
            }
        )
        if previous_release_id is not UNSET:
            field_dict["previous_release_id"] = previous_release_id
        if previous_deployment_id is not UNSET:
            field_dict["previous_deployment_id"] = previous_deployment_id
        if previous_activation_id is not UNSET:
            field_dict["previous_activation_id"] = previous_activation_id

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        id = UUID(d.pop("id"))

        release_id = UUID(d.pop("release_id"))

        environment = d.pop("environment")

        _previous_release_id = d.pop("previous_release_id", UNSET)
        previous_release_id: UUID | Unset
        if isinstance(_previous_release_id, Unset):
            previous_release_id = UNSET
        else:
            previous_release_id = UUID(_previous_release_id)

        _previous_deployment_id = d.pop("previous_deployment_id", UNSET)
        previous_deployment_id: UUID | Unset
        if isinstance(_previous_deployment_id, Unset):
            previous_deployment_id = UNSET
        else:
            previous_deployment_id = UUID(_previous_deployment_id)

        _previous_activation_id = d.pop("previous_activation_id", UNSET)
        previous_activation_id: UUID | Unset
        if isinstance(_previous_activation_id, Unset):
            previous_activation_id = UNSET
        else:
            previous_activation_id = UUID(_previous_activation_id)

        release_diff_project_activation = cls(
            id=id,
            release_id=release_id,
            environment=environment,
            previous_release_id=previous_release_id,
            previous_deployment_id=previous_deployment_id,
            previous_activation_id=previous_activation_id,
        )

        release_diff_project_activation.additional_properties = d
        return release_diff_project_activation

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
