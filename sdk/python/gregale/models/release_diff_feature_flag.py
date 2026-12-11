from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_diff_feature_flag_type import ReleaseDiffFeatureFlagType, check_release_diff_feature_flag_type
from ..types import UNSET, Unset

T = TypeVar("T", bound="ReleaseDiffFeatureFlag")


@_attrs_define
class ReleaseDiffFeatureFlag:
    """A recorded feature flag type, enabled state, kill switch, and Boolean default."""

    type_: ReleaseDiffFeatureFlagType
    enabled: bool
    killed: bool
    boolean_default: bool | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        type_: str = self.type_

        enabled = self.enabled

        killed = self.killed

        boolean_default = self.boolean_default

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "type": type_,
                "enabled": enabled,
                "killed": killed,
            }
        )
        if boolean_default is not UNSET:
            field_dict["boolean_default"] = boolean_default

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        type_ = check_release_diff_feature_flag_type(d.pop("type"))

        enabled = d.pop("enabled")

        killed = d.pop("killed")

        boolean_default = d.pop("boolean_default", UNSET)

        release_diff_feature_flag = cls(
            type_=type_,
            enabled=enabled,
            killed=killed,
            boolean_default=boolean_default,
        )

        release_diff_feature_flag.additional_properties = d
        return release_diff_feature_flag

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
