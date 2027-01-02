from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="UpdateSandboxRequest")


@_attrs_define
class UpdateSandboxRequest:
    """New timeouts for a live sandbox session, or a new disk size or retention for a persistent one."""

    idle_timeout_s: int | Unset = UNSET
    lifetime_s: int | Unset = UNSET
    volume_gb: int | Unset = UNSET
    paused_retention_s: int | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        idle_timeout_s = self.idle_timeout_s

        lifetime_s = self.lifetime_s

        volume_gb = self.volume_gb

        paused_retention_s = self.paused_retention_s

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update({})
        if idle_timeout_s is not UNSET:
            field_dict["idle_timeout_s"] = idle_timeout_s
        if lifetime_s is not UNSET:
            field_dict["lifetime_s"] = lifetime_s
        if volume_gb is not UNSET:
            field_dict["volume_gb"] = volume_gb
        if paused_retention_s is not UNSET:
            field_dict["paused_retention_s"] = paused_retention_s

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        idle_timeout_s = d.pop("idle_timeout_s", UNSET)

        lifetime_s = d.pop("lifetime_s", UNSET)

        volume_gb = d.pop("volume_gb", UNSET)

        paused_retention_s = d.pop("paused_retention_s", UNSET)

        update_sandbox_request = cls(
            idle_timeout_s=idle_timeout_s,
            lifetime_s=lifetime_s,
            volume_gb=volume_gb,
            paused_retention_s=paused_retention_s,
        )

        update_sandbox_request.additional_properties = d
        return update_sandbox_request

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
