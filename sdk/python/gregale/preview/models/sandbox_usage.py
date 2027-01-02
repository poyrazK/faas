from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.sandbox_usage_charge import SandboxUsageCharge
    from ..models.sandbox_usage_estimate import SandboxUsageEstimate


T = TypeVar("T", bound="SandboxUsage")


@_attrs_define
class SandboxUsage:
    """A sandbox session's measured use so far, across pauses and resumes, and its charge."""

    sandbox_id: str
    measured_seconds: float
    running_seconds: float
    paused_seconds: float
    frozen_seconds: float
    gb_hours: float
    peak_memory_mb: int
    final: bool
    charge: SandboxUsageCharge
    """What a sandbox session's running time costs this month, in thousandths of a cent."""
    estimate: SandboxUsageEstimate
    """Deprecated price estimate of a sandbox session. Use charge instead."""
    updated_at: datetime.datetime | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        sandbox_id = self.sandbox_id

        measured_seconds = self.measured_seconds

        running_seconds = self.running_seconds

        paused_seconds = self.paused_seconds

        frozen_seconds = self.frozen_seconds

        gb_hours = self.gb_hours

        peak_memory_mb = self.peak_memory_mb

        final = self.final

        charge = self.charge.to_dict()

        estimate = self.estimate.to_dict()

        updated_at: str | Unset = UNSET
        if not isinstance(self.updated_at, Unset):
            updated_at = self.updated_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "sandbox_id": sandbox_id,
                "measured_seconds": measured_seconds,
                "running_seconds": running_seconds,
                "paused_seconds": paused_seconds,
                "frozen_seconds": frozen_seconds,
                "gb_hours": gb_hours,
                "peak_memory_mb": peak_memory_mb,
                "final": final,
                "charge": charge,
                "estimate": estimate,
            }
        )
        if updated_at is not UNSET:
            field_dict["updated_at"] = updated_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.sandbox_usage_charge import SandboxUsageCharge
        from ..models.sandbox_usage_estimate import SandboxUsageEstimate

        d = dict(src_dict)
        sandbox_id = d.pop("sandbox_id")

        measured_seconds = d.pop("measured_seconds")

        running_seconds = d.pop("running_seconds")

        paused_seconds = d.pop("paused_seconds")

        frozen_seconds = d.pop("frozen_seconds")

        gb_hours = d.pop("gb_hours")

        peak_memory_mb = d.pop("peak_memory_mb")

        final = d.pop("final")

        charge = SandboxUsageCharge.from_dict(d.pop("charge"))

        estimate = SandboxUsageEstimate.from_dict(d.pop("estimate"))

        _updated_at = d.pop("updated_at", UNSET)
        updated_at: datetime.datetime | Unset
        if isinstance(_updated_at, Unset):
            updated_at = UNSET
        else:
            updated_at = datetime.datetime.fromisoformat(_updated_at)

        sandbox_usage = cls(
            sandbox_id=sandbox_id,
            measured_seconds=measured_seconds,
            running_seconds=running_seconds,
            paused_seconds=paused_seconds,
            frozen_seconds=frozen_seconds,
            gb_hours=gb_hours,
            peak_memory_mb=peak_memory_mb,
            final=final,
            charge=charge,
            estimate=estimate,
            updated_at=updated_at,
        )

        sandbox_usage.additional_properties = d
        return sandbox_usage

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
