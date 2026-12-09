from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="UpdateProjectEnvironmentRequest")


@_attrs_define
class UpdateProjectEnvironmentRequest:
    """Protection policy update for a project environment."""

    promotion_backup_warn_before_seconds: int | Unset = UNSET
    protected: bool | Unset = UNSET
    promotion_backup_max_age_seconds: int | Unset = UNSET
    """Maximum original capture age for the latest verified portable backup at promotion admission. Zero disables
    the policy. A positive limit requires a protected environment and an administrator."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        promotion_backup_warn_before_seconds = self.promotion_backup_warn_before_seconds

        protected = self.protected

        promotion_backup_max_age_seconds = self.promotion_backup_max_age_seconds

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update({})
        if promotion_backup_warn_before_seconds is not UNSET:
            field_dict["promotion_backup_warn_before_seconds"] = promotion_backup_warn_before_seconds
        if protected is not UNSET:
            field_dict["protected"] = protected
        if promotion_backup_max_age_seconds is not UNSET:
            field_dict["promotion_backup_max_age_seconds"] = promotion_backup_max_age_seconds

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        promotion_backup_warn_before_seconds = d.pop("promotion_backup_warn_before_seconds", UNSET)

        protected = d.pop("protected", UNSET)

        promotion_backup_max_age_seconds = d.pop("promotion_backup_max_age_seconds", UNSET)

        update_project_environment_request = cls(
            promotion_backup_warn_before_seconds=promotion_backup_warn_before_seconds,
            protected=protected,
            promotion_backup_max_age_seconds=promotion_backup_max_age_seconds,
        )

        update_project_environment_request.additional_properties = d
        return update_project_environment_request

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
