from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_event_recovery_receipt import ReleaseEventRecoveryReceipt
    from ..models.release_event_routing_receipt_recovery import ReleaseEventRoutingReceiptRecovery
    from ..models.release_event_routing_recovery_group import ReleaseEventRoutingRecoveryGroup


T = TypeVar("T", bound="ReleaseEventRoutingReceiptEvidence")


@_attrs_define
class ReleaseEventRoutingReceiptEvidence:
    """Retained evidence for one original receipt reviewed during routing recovery."""

    receipt: ReleaseEventRecoveryReceipt
    """An original event receipt with evidence relevant to release recovery."""
    status: str
    """Current evidence status. Values include unverified, verified_delivery, eligible_for_recovery, ineligible and
    recovery_approved."""
    observed_at: datetime.datetime
    """When Gregale read this evidence."""
    reason: str | Unset = UNSET
    """Why the receipt is unverified. Values include routing_pending, handler_pending, history_missing,
    deployment_unverified and evidence_limit."""
    recovery: ReleaseEventRoutingRecoveryGroup | Unset = UNSET
    """A group of related approved jobs in the incident recovery history."""
    approved_recovery: ReleaseEventRoutingReceiptRecovery | Unset = UNSET
    """Current routing and handler evidence for the backfill item that recovered the watched acceptance."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        receipt = self.receipt.to_dict()

        status = self.status

        observed_at = self.observed_at.isoformat()

        reason = self.reason

        recovery: dict[str, Any] | Unset = UNSET
        if not isinstance(self.recovery, Unset):
            recovery = self.recovery.to_dict()

        approved_recovery: dict[str, Any] | Unset = UNSET
        if not isinstance(self.approved_recovery, Unset):
            approved_recovery = self.approved_recovery.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "receipt": receipt,
                "status": status,
                "observed_at": observed_at,
            }
        )
        if reason is not UNSET:
            field_dict["reason"] = reason
        if recovery is not UNSET:
            field_dict["recovery"] = recovery
        if approved_recovery is not UNSET:
            field_dict["approved_recovery"] = approved_recovery

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_event_recovery_receipt import ReleaseEventRecoveryReceipt
        from ..models.release_event_routing_receipt_recovery import ReleaseEventRoutingReceiptRecovery
        from ..models.release_event_routing_recovery_group import ReleaseEventRoutingRecoveryGroup

        d = dict(src_dict)
        receipt = ReleaseEventRecoveryReceipt.from_dict(d.pop("receipt"))

        status = d.pop("status")

        observed_at = datetime.datetime.fromisoformat(d.pop("observed_at"))

        reason = d.pop("reason", UNSET)

        _recovery = d.pop("recovery", UNSET)
        recovery: ReleaseEventRoutingRecoveryGroup | Unset
        if isinstance(_recovery, Unset):
            recovery = UNSET
        else:
            recovery = ReleaseEventRoutingRecoveryGroup.from_dict(_recovery)

        _approved_recovery = d.pop("approved_recovery", UNSET)
        approved_recovery: ReleaseEventRoutingReceiptRecovery | Unset
        if isinstance(_approved_recovery, Unset):
            approved_recovery = UNSET
        else:
            approved_recovery = ReleaseEventRoutingReceiptRecovery.from_dict(_approved_recovery)

        release_event_routing_receipt_evidence = cls(
            receipt=receipt,
            status=status,
            observed_at=observed_at,
            reason=reason,
            recovery=recovery,
            approved_recovery=approved_recovery,
        )

        release_event_routing_receipt_evidence.additional_properties = d
        return release_event_routing_receipt_evidence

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
