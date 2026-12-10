from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.comparison_repair_rollout_preset import (
    ComparisonRepairRolloutPreset,
    check_comparison_repair_rollout_preset,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.comparison_canary_abort_receipt import ComparisonCanaryAbortReceipt
    from ..models.comparison_canary_advance_receipt import ComparisonCanaryAdvanceReceipt
    from ..models.comparison_canary_health import ComparisonCanaryHealth
    from ..models.comparison_canary_verification import ComparisonCanaryVerification


T = TypeVar("T", bound="ComparisonRepairRollout")


@_attrs_define
class ComparisonRepairRollout:
    """Guarded production rollout progress for an approved comparison repair."""

    preset: ComparisonRepairRolloutPreset
    status: str
    step: int
    total_steps: int
    traffic_percent: int
    predecessor_deployment_id: UUID
    check: ComparisonCanaryVerification | Unset = UNSET
    """The verification associated with a reviewed comparison canary stage."""
    abort: ComparisonCanaryAbortReceipt | Unset = UNSET
    """Committed exact abort and predecessor restoration. Current production traffic and the original GET are
    reported separately."""
    health: ComparisonCanaryHealth | Unset = UNSET
    """Latest recorded canary observation for the exact candidate and predecessor. The current production split is
    a separate snapshot."""
    advances: list[ComparisonCanaryAdvanceReceipt] | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        preset: str = self.preset

        status = self.status

        step = self.step

        total_steps = self.total_steps

        traffic_percent = self.traffic_percent

        predecessor_deployment_id = str(self.predecessor_deployment_id)

        check: dict[str, Any] | Unset = UNSET
        if not isinstance(self.check, Unset):
            check = self.check.to_dict()

        abort: dict[str, Any] | Unset = UNSET
        if not isinstance(self.abort, Unset):
            abort = self.abort.to_dict()

        health: dict[str, Any] | Unset = UNSET
        if not isinstance(self.health, Unset):
            health = self.health.to_dict()

        advances: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.advances, Unset):
            advances = []
            for advances_item_data in self.advances:
                advances_item = advances_item_data.to_dict()
                advances.append(advances_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "preset": preset,
                "status": status,
                "step": step,
                "total_steps": total_steps,
                "traffic_percent": traffic_percent,
                "predecessor_deployment_id": predecessor_deployment_id,
            }
        )
        if check is not UNSET:
            field_dict["check"] = check
        if abort is not UNSET:
            field_dict["abort"] = abort
        if health is not UNSET:
            field_dict["health"] = health
        if advances is not UNSET:
            field_dict["advances"] = advances

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.comparison_canary_abort_receipt import ComparisonCanaryAbortReceipt
        from ..models.comparison_canary_advance_receipt import ComparisonCanaryAdvanceReceipt
        from ..models.comparison_canary_health import ComparisonCanaryHealth
        from ..models.comparison_canary_verification import ComparisonCanaryVerification

        d = dict(src_dict)
        preset = check_comparison_repair_rollout_preset(d.pop("preset"))

        status = d.pop("status")

        step = d.pop("step")

        total_steps = d.pop("total_steps")

        traffic_percent = d.pop("traffic_percent")

        predecessor_deployment_id = UUID(d.pop("predecessor_deployment_id"))

        _check = d.pop("check", UNSET)
        check: ComparisonCanaryVerification | Unset
        if isinstance(_check, Unset):
            check = UNSET
        else:
            check = ComparisonCanaryVerification.from_dict(_check)

        _abort = d.pop("abort", UNSET)
        abort: ComparisonCanaryAbortReceipt | Unset
        if isinstance(_abort, Unset):
            abort = UNSET
        else:
            abort = ComparisonCanaryAbortReceipt.from_dict(_abort)

        _health = d.pop("health", UNSET)
        health: ComparisonCanaryHealth | Unset
        if isinstance(_health, Unset):
            health = UNSET
        else:
            health = ComparisonCanaryHealth.from_dict(_health)

        _advances = d.pop("advances", UNSET)
        advances: list[ComparisonCanaryAdvanceReceipt] | Unset = UNSET
        if _advances is not UNSET:
            advances = []
            for advances_item_data in _advances:
                advances_item = ComparisonCanaryAdvanceReceipt.from_dict(advances_item_data)

                advances.append(advances_item)

        comparison_repair_rollout = cls(
            preset=preset,
            status=status,
            step=step,
            total_steps=total_steps,
            traffic_percent=traffic_percent,
            predecessor_deployment_id=predecessor_deployment_id,
            check=check,
            abort=abort,
            health=health,
            advances=advances,
        )

        comparison_repair_rollout.additional_properties = d
        return comparison_repair_rollout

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
