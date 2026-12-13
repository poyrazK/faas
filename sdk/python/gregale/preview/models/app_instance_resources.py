from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="AppInstanceResources")


@_attrs_define
class AppInstanceResources:
    """Recent app cgroup resource usage. Omitted on instances without a fresh sample."""

    sampled_at: datetime.datetime
    memory_mb: int
    """App cgroup or estimated guest memory use in MiB."""
    memory_limit_mb: int | Unset = UNSET
    """Memory limit in MiB for the same scope as memory_mb."""
    cpu_peak_cores: float | Unset = UNSET
    """Recent peak app cgroup CPU usage in cores."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        sampled_at = self.sampled_at.isoformat()

        memory_mb = self.memory_mb

        memory_limit_mb = self.memory_limit_mb

        cpu_peak_cores = self.cpu_peak_cores

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "sampled_at": sampled_at,
                "memory_mb": memory_mb,
            }
        )
        if memory_limit_mb is not UNSET:
            field_dict["memory_limit_mb"] = memory_limit_mb
        if cpu_peak_cores is not UNSET:
            field_dict["cpu_peak_cores"] = cpu_peak_cores

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        sampled_at = datetime.datetime.fromisoformat(d.pop("sampled_at"))

        memory_mb = d.pop("memory_mb")

        memory_limit_mb = d.pop("memory_limit_mb", UNSET)

        cpu_peak_cores = d.pop("cpu_peak_cores", UNSET)

        app_instance_resources = cls(
            sampled_at=sampled_at,
            memory_mb=memory_mb,
            memory_limit_mb=memory_limit_mb,
            cpu_peak_cores=cpu_peak_cores,
        )

        app_instance_resources.additional_properties = d
        return app_instance_resources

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
