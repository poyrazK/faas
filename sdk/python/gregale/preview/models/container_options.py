from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.sysctl import Sysctl
    from ..models.tmpfs_mount import TmpfsMount


T = TypeVar("T", bound="ContainerOptions")


@_attrs_define
class ContainerOptions:
    """A Compose service's sysctls, cap_add, cap_drop, shm_size and tmpfs, applied by its guest to the app process
    (ADR-20261213183620).

    """

    sysctls: list[Sysctl] | Unset = UNSET
    """Kernel parameters set before the app starts, sorted by name."""
    cap_add: list[str] | Unset = UNSET
    """Capabilities granted to a non-root app user, without CAP_, sorted."""
    cap_drop: list[str] | Unset = UNSET
    """Capabilities removed from the app's bounding set, without CAP_, or just ALL."""
    shm_size_bytes: int | Unset = UNSET
    """Size of /dev/shm; omitted keeps the kernel default."""
    tmpfs: list[TmpfsMount] | Unset = UNSET
    """RAM-backed directories mounted before the app starts, sorted by target."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        sysctls: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.sysctls, Unset):
            sysctls = []
            for sysctls_item_data in self.sysctls:
                sysctls_item = sysctls_item_data.to_dict()
                sysctls.append(sysctls_item)

        cap_add: list[str] | Unset = UNSET
        if not isinstance(self.cap_add, Unset):
            cap_add = self.cap_add

        cap_drop: list[str] | Unset = UNSET
        if not isinstance(self.cap_drop, Unset):
            cap_drop = self.cap_drop

        shm_size_bytes = self.shm_size_bytes

        tmpfs: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.tmpfs, Unset):
            tmpfs = []
            for tmpfs_item_data in self.tmpfs:
                tmpfs_item = tmpfs_item_data.to_dict()
                tmpfs.append(tmpfs_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update({})
        if sysctls is not UNSET:
            field_dict["sysctls"] = sysctls
        if cap_add is not UNSET:
            field_dict["cap_add"] = cap_add
        if cap_drop is not UNSET:
            field_dict["cap_drop"] = cap_drop
        if shm_size_bytes is not UNSET:
            field_dict["shm_size_bytes"] = shm_size_bytes
        if tmpfs is not UNSET:
            field_dict["tmpfs"] = tmpfs

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.sysctl import Sysctl
        from ..models.tmpfs_mount import TmpfsMount

        d = dict(src_dict)
        _sysctls = d.pop("sysctls", UNSET)
        sysctls: list[Sysctl] | Unset = UNSET
        if _sysctls is not UNSET:
            sysctls = []
            for sysctls_item_data in _sysctls:
                sysctls_item = Sysctl.from_dict(sysctls_item_data)

                sysctls.append(sysctls_item)

        cap_add = cast(list[str], d.pop("cap_add", UNSET))

        cap_drop = cast(list[str], d.pop("cap_drop", UNSET))

        shm_size_bytes = d.pop("shm_size_bytes", UNSET)

        _tmpfs = d.pop("tmpfs", UNSET)
        tmpfs: list[TmpfsMount] | Unset = UNSET
        if _tmpfs is not UNSET:
            tmpfs = []
            for tmpfs_item_data in _tmpfs:
                tmpfs_item = TmpfsMount.from_dict(tmpfs_item_data)

                tmpfs.append(tmpfs_item)

        container_options = cls(
            sysctls=sysctls,
            cap_add=cap_add,
            cap_drop=cap_drop,
            shm_size_bytes=shm_size_bytes,
            tmpfs=tmpfs,
        )

        container_options.additional_properties = d
        return container_options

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
