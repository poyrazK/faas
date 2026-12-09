from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="ComparisonCanaryAbortReceipt")


@_attrs_define
class ComparisonCanaryAbortReceipt:
    """Committed exact abort and predecessor restoration. Current production traffic and the original GET are reported
    separately.

    """

    comparison_id: UUID
    promotion_attempt_id: str
    step: int
    traffic_percent: int
    app_id: UUID
    deployment_id: UUID
    predecessor_deployment_id: UUID
    audit_id: str
    committed_at: datetime.datetime
    restored_traffic_percent: int
    reason: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        comparison_id = str(self.comparison_id)

        promotion_attempt_id = self.promotion_attempt_id

        step = self.step

        traffic_percent = self.traffic_percent

        app_id = str(self.app_id)

        deployment_id = str(self.deployment_id)

        predecessor_deployment_id = str(self.predecessor_deployment_id)

        audit_id = self.audit_id

        committed_at = self.committed_at.isoformat()

        restored_traffic_percent = self.restored_traffic_percent

        reason = self.reason

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "comparison_id": comparison_id,
                "promotion_attempt_id": promotion_attempt_id,
                "step": step,
                "traffic_percent": traffic_percent,
                "app_id": app_id,
                "deployment_id": deployment_id,
                "predecessor_deployment_id": predecessor_deployment_id,
                "audit_id": audit_id,
                "committed_at": committed_at,
                "restored_traffic_percent": restored_traffic_percent,
            }
        )
        if reason is not UNSET:
            field_dict["reason"] = reason

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        comparison_id = UUID(d.pop("comparison_id"))

        promotion_attempt_id = d.pop("promotion_attempt_id")

        step = d.pop("step")

        traffic_percent = d.pop("traffic_percent")

        app_id = UUID(d.pop("app_id"))

        deployment_id = UUID(d.pop("deployment_id"))

        predecessor_deployment_id = UUID(d.pop("predecessor_deployment_id"))

        audit_id = d.pop("audit_id")

        committed_at = datetime.datetime.fromisoformat(d.pop("committed_at"))

        restored_traffic_percent = d.pop("restored_traffic_percent")

        reason = d.pop("reason", UNSET)

        comparison_canary_abort_receipt = cls(
            comparison_id=comparison_id,
            promotion_attempt_id=promotion_attempt_id,
            step=step,
            traffic_percent=traffic_percent,
            app_id=app_id,
            deployment_id=deployment_id,
            predecessor_deployment_id=predecessor_deployment_id,
            audit_id=audit_id,
            committed_at=committed_at,
            restored_traffic_percent=restored_traffic_percent,
            reason=reason,
        )

        comparison_canary_abort_receipt.additional_properties = d
        return comparison_canary_abort_receipt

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
