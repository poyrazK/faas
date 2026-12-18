from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="ComparisonCanaryAdvanceGuard")


@_attrs_define
class ComparisonCanaryAdvanceGuard:
    """Exact reviewed candidate step, traffic split and intended next stage of an accepted balanced comparison."""

    comparison_id: UUID
    promotion_attempt_id: str
    step: int
    traffic_percent: int
    predecessor_deployment_id: UUID
    next_traffic_percent: int
    reason: str
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        comparison_id = str(self.comparison_id)

        promotion_attempt_id = self.promotion_attempt_id

        step = self.step

        traffic_percent = self.traffic_percent

        predecessor_deployment_id = str(self.predecessor_deployment_id)

        next_traffic_percent = self.next_traffic_percent

        reason = self.reason

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "comparison_id": comparison_id,
                "promotion_attempt_id": promotion_attempt_id,
                "step": step,
                "traffic_percent": traffic_percent,
                "predecessor_deployment_id": predecessor_deployment_id,
                "next_traffic_percent": next_traffic_percent,
                "reason": reason,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        comparison_id = UUID(d.pop("comparison_id"))

        promotion_attempt_id = d.pop("promotion_attempt_id")

        step = d.pop("step")

        traffic_percent = d.pop("traffic_percent")

        predecessor_deployment_id = UUID(d.pop("predecessor_deployment_id"))

        next_traffic_percent = d.pop("next_traffic_percent")

        reason = d.pop("reason")

        comparison_canary_advance_guard = cls(
            comparison_id=comparison_id,
            promotion_attempt_id=promotion_attempt_id,
            step=step,
            traffic_percent=traffic_percent,
            predecessor_deployment_id=predecessor_deployment_id,
            next_traffic_percent=next_traffic_percent,
            reason=reason,
        )

        comparison_canary_advance_guard.additional_properties = d
        return comparison_canary_advance_guard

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
