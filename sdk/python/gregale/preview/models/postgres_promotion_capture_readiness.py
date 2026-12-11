from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.postgres_promotion_capture_readiness_status import (
    PostgresPromotionCaptureReadinessStatus,
    check_postgres_promotion_capture_readiness_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.postgres_promotion_capture_delivery_evidence import PostgresPromotionCaptureDeliveryEvidence
    from ..models.postgres_promotion_capture_readiness_check import PostgresPromotionCaptureReadinessCheck
    from ..models.postgres_promotion_capture_samples import PostgresPromotionCaptureSamples


T = TypeVar("T", bound="PostgresPromotionCaptureReadiness")


@_attrs_define
class PostgresPromotionCaptureReadiness:
    """Point-in-time readiness for capturing a comparison and using the configured regression webhook, if any."""

    status: PostgresPromotionCaptureReadinessStatus
    checked_at: datetime.datetime
    checks: list[PostgresPromotionCaptureReadinessCheck]
    samples: PostgresPromotionCaptureSamples | Unset = UNSET
    """Observed query sampling coverage used to decide whether comparisons are ready."""
    delivery_evidence: PostgresPromotionCaptureDeliveryEvidence | Unset = UNSET
    """Latest retained successful delivery for this webhook selection and policy revision, when present."""
    retry_at: datetime.datetime | Unset = UNSET
    """Suggested next check based on recent collection cadence."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        checked_at = self.checked_at.isoformat()

        checks = []
        for checks_item_data in self.checks:
            checks_item = checks_item_data.to_dict()
            checks.append(checks_item)

        samples: dict[str, Any] | Unset = UNSET
        if not isinstance(self.samples, Unset):
            samples = self.samples.to_dict()

        delivery_evidence: dict[str, Any] | Unset = UNSET
        if not isinstance(self.delivery_evidence, Unset):
            delivery_evidence = self.delivery_evidence.to_dict()

        retry_at: str | Unset = UNSET
        if not isinstance(self.retry_at, Unset):
            retry_at = self.retry_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "checked_at": checked_at,
                "checks": checks,
            }
        )
        if samples is not UNSET:
            field_dict["samples"] = samples
        if delivery_evidence is not UNSET:
            field_dict["delivery_evidence"] = delivery_evidence
        if retry_at is not UNSET:
            field_dict["retry_at"] = retry_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.postgres_promotion_capture_delivery_evidence import PostgresPromotionCaptureDeliveryEvidence
        from ..models.postgres_promotion_capture_readiness_check import PostgresPromotionCaptureReadinessCheck
        from ..models.postgres_promotion_capture_samples import PostgresPromotionCaptureSamples

        d = dict(src_dict)
        status = check_postgres_promotion_capture_readiness_status(d.pop("status"))

        checked_at = datetime.datetime.fromisoformat(d.pop("checked_at"))

        checks = []
        _checks = d.pop("checks")
        for checks_item_data in _checks:
            checks_item = PostgresPromotionCaptureReadinessCheck.from_dict(checks_item_data)

            checks.append(checks_item)

        _samples = d.pop("samples", UNSET)
        samples: PostgresPromotionCaptureSamples | Unset
        if isinstance(_samples, Unset):
            samples = UNSET
        else:
            samples = PostgresPromotionCaptureSamples.from_dict(_samples)

        _delivery_evidence = d.pop("delivery_evidence", UNSET)
        delivery_evidence: PostgresPromotionCaptureDeliveryEvidence | Unset
        if isinstance(_delivery_evidence, Unset):
            delivery_evidence = UNSET
        else:
            delivery_evidence = PostgresPromotionCaptureDeliveryEvidence.from_dict(_delivery_evidence)

        _retry_at = d.pop("retry_at", UNSET)
        retry_at: datetime.datetime | Unset
        if isinstance(_retry_at, Unset):
            retry_at = UNSET
        else:
            retry_at = datetime.datetime.fromisoformat(_retry_at)

        postgres_promotion_capture_readiness = cls(
            status=status,
            checked_at=checked_at,
            checks=checks,
            samples=samples,
            delivery_evidence=delivery_evidence,
            retry_at=retry_at,
        )

        postgres_promotion_capture_readiness.additional_properties = d
        return postgres_promotion_capture_readiness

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
