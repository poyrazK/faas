from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_retention_target import ReleaseRetentionTarget


T = TypeVar("T", bound="OrgScheduleReleaseRecoveryRetentionBody")


@_attrs_define
class OrgScheduleReleaseRecoveryRetentionBody:
    target: ReleaseRetentionTarget | Unset = UNSET
    """Release retention target."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        target: dict[str, Any] | Unset = UNSET
        if not isinstance(self.target, Unset):
            target = self.target.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update({})
        if target is not UNSET:
            field_dict["target"] = target

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_retention_target import ReleaseRetentionTarget

        d = dict(src_dict)
        _target = d.pop("target", UNSET)
        target: ReleaseRetentionTarget | Unset
        if isinstance(_target, Unset):
            target = UNSET
        else:
            target = ReleaseRetentionTarget.from_dict(_target)

        org_schedule_release_recovery_retention_body = cls(
            target=target,
        )

        org_schedule_release_recovery_retention_body.additional_properties = d
        return org_schedule_release_recovery_retention_body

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
