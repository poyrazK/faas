from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.postgres_promotion_capture_delivery_evidence_status import (
    PostgresPromotionCaptureDeliveryEvidenceStatus,
    check_postgres_promotion_capture_delivery_evidence_status,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="PostgresPromotionCaptureDeliveryEvidence")


@_attrs_define
class PostgresPromotionCaptureDeliveryEvidence:
    """Latest retained successful delivery for this webhook selection and policy revision, when present."""

    status: PostgresPromotionCaptureDeliveryEvidenceStatus
    promotion_id: UUID | Unset = UNSET
    delivery_id: UUID | Unset = UNSET
    delivered_at: datetime.datetime | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        promotion_id: str | Unset = UNSET
        if not isinstance(self.promotion_id, Unset):
            promotion_id = str(self.promotion_id)

        delivery_id: str | Unset = UNSET
        if not isinstance(self.delivery_id, Unset):
            delivery_id = str(self.delivery_id)

        delivered_at: str | Unset = UNSET
        if not isinstance(self.delivered_at, Unset):
            delivered_at = self.delivered_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
            }
        )
        if promotion_id is not UNSET:
            field_dict["promotion_id"] = promotion_id
        if delivery_id is not UNSET:
            field_dict["delivery_id"] = delivery_id
        if delivered_at is not UNSET:
            field_dict["delivered_at"] = delivered_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        status = check_postgres_promotion_capture_delivery_evidence_status(d.pop("status"))

        _promotion_id = d.pop("promotion_id", UNSET)
        promotion_id: UUID | Unset
        if isinstance(_promotion_id, Unset):
            promotion_id = UNSET
        else:
            promotion_id = UUID(_promotion_id)

        _delivery_id = d.pop("delivery_id", UNSET)
        delivery_id: UUID | Unset
        if isinstance(_delivery_id, Unset):
            delivery_id = UNSET
        else:
            delivery_id = UUID(_delivery_id)

        _delivered_at = d.pop("delivered_at", UNSET)
        delivered_at: datetime.datetime | Unset
        if isinstance(_delivered_at, Unset):
            delivered_at = UNSET
        else:
            delivered_at = datetime.datetime.fromisoformat(_delivered_at)

        postgres_promotion_capture_delivery_evidence = cls(
            status=status,
            promotion_id=promotion_id,
            delivery_id=delivery_id,
            delivered_at=delivered_at,
        )

        postgres_promotion_capture_delivery_evidence.additional_properties = d
        return postgres_promotion_capture_delivery_evidence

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
