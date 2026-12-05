from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_release_effective_config_key_from_origin import (
    ProjectReleaseEffectiveConfigKeyFromOrigin,
    check_project_release_effective_config_key_from_origin,
)
from ..models.project_release_effective_config_key_kind import (
    ProjectReleaseEffectiveConfigKeyKind,
    check_project_release_effective_config_key_kind,
)
from ..models.project_release_effective_config_key_to_origin import (
    ProjectReleaseEffectiveConfigKeyToOrigin,
    check_project_release_effective_config_key_to_origin,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="ProjectReleaseEffectiveConfigKey")


@_attrs_define
class ProjectReleaseEffectiveConfigKey:
    """One effective variable key change with its configuration origin on each side."""

    key: str
    kind: ProjectReleaseEffectiveConfigKeyKind
    from_origin: ProjectReleaseEffectiveConfigKeyFromOrigin | Unset = UNSET
    to_origin: ProjectReleaseEffectiveConfigKeyToOrigin | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        key = self.key

        kind: str = self.kind

        from_origin: str | Unset = UNSET
        if not isinstance(self.from_origin, Unset):
            from_origin = self.from_origin

        to_origin: str | Unset = UNSET
        if not isinstance(self.to_origin, Unset):
            to_origin = self.to_origin

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "key": key,
                "kind": kind,
            }
        )
        if from_origin is not UNSET:
            field_dict["from_origin"] = from_origin
        if to_origin is not UNSET:
            field_dict["to_origin"] = to_origin

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        key = d.pop("key")

        kind = check_project_release_effective_config_key_kind(d.pop("kind"))

        _from_origin = d.pop("from_origin", UNSET)
        from_origin: ProjectReleaseEffectiveConfigKeyFromOrigin | Unset
        if isinstance(_from_origin, Unset):
            from_origin = UNSET
        else:
            from_origin = check_project_release_effective_config_key_from_origin(_from_origin)

        _to_origin = d.pop("to_origin", UNSET)
        to_origin: ProjectReleaseEffectiveConfigKeyToOrigin | Unset
        if isinstance(_to_origin, Unset):
            to_origin = UNSET
        else:
            to_origin = check_project_release_effective_config_key_to_origin(_to_origin)

        project_release_effective_config_key = cls(
            key=key,
            kind=kind,
            from_origin=from_origin,
            to_origin=to_origin,
        )

        project_release_effective_config_key.additional_properties = d
        return project_release_effective_config_key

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
