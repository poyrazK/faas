from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="TmpfsMount")


@_attrs_define
class TmpfsMount:
    """A Compose tmpfs mount."""

    target: str
    """Absolute directory the tmpfs is mounted at."""
    size_bytes: int | Unset = UNSET
    """Size in bytes, at most half the guest's RAM; omitted is the kernel default."""
    mode: int | Unset = UNSET
    """Permission bits; omitted means 01777."""
    noexec: bool | Unset = UNSET
    """Mount without execute permission."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        target = self.target

        size_bytes = self.size_bytes

        mode = self.mode

        noexec = self.noexec

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "target": target,
            }
        )
        if size_bytes is not UNSET:
            field_dict["size_bytes"] = size_bytes
        if mode is not UNSET:
            field_dict["mode"] = mode
        if noexec is not UNSET:
            field_dict["noexec"] = noexec

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        target = d.pop("target")

        size_bytes = d.pop("size_bytes", UNSET)

        mode = d.pop("mode", UNSET)

        noexec = d.pop("noexec", UNSET)

        tmpfs_mount = cls(
            target=target,
            size_bytes=size_bytes,
            mode=mode,
            noexec=noexec,
        )

        tmpfs_mount.additional_properties = d
        return tmpfs_mount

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
