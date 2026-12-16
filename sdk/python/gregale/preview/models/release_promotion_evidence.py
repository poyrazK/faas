from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.promotion_serving_verifications import PromotionServingVerifications
    from ..models.rollback_operation import RollbackOperation


T = TypeVar("T", bound="ReleasePromotionEvidence")


@_attrs_define
class ReleasePromotionEvidence:
    """The most recent accepted guarded promotion for this exact deployment, with its recorded observations."""

    attempt_id: str
    accepted_at: datetime.datetime
    predecessor_deployment_id: str
    verification: PromotionServingVerifications | Unset = UNSET
    """The recorded serving checks associated with a promotion."""
    rollback: RollbackOperation | Unset = UNSET
    """Durable progress of a rollback. A checked historical rollback reports its binding gates; a plain rollback
    (manual, dashboard, alert, or first-wake 5xx auto-rollback) reports preparing until its target serves (complete,
    with recovery_ms) or fails. This receipt grants no authority to reuse binding evidence or move traffic for
    another operation."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        attempt_id = self.attempt_id

        accepted_at = self.accepted_at.isoformat()

        predecessor_deployment_id = self.predecessor_deployment_id

        verification: dict[str, Any] | Unset = UNSET
        if not isinstance(self.verification, Unset):
            verification = self.verification.to_dict()

        rollback: dict[str, Any] | Unset = UNSET
        if not isinstance(self.rollback, Unset):
            rollback = self.rollback.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "attempt_id": attempt_id,
                "accepted_at": accepted_at,
                "predecessor_deployment_id": predecessor_deployment_id,
            }
        )
        if verification is not UNSET:
            field_dict["verification"] = verification
        if rollback is not UNSET:
            field_dict["rollback"] = rollback

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.promotion_serving_verifications import PromotionServingVerifications
        from ..models.rollback_operation import RollbackOperation

        d = dict(src_dict)
        attempt_id = d.pop("attempt_id")

        accepted_at = datetime.datetime.fromisoformat(d.pop("accepted_at"))

        predecessor_deployment_id = d.pop("predecessor_deployment_id")

        _verification = d.pop("verification", UNSET)
        verification: PromotionServingVerifications | Unset
        if isinstance(_verification, Unset):
            verification = UNSET
        else:
            verification = PromotionServingVerifications.from_dict(_verification)

        _rollback = d.pop("rollback", UNSET)
        rollback: RollbackOperation | Unset
        if isinstance(_rollback, Unset):
            rollback = UNSET
        else:
            rollback = RollbackOperation.from_dict(_rollback)

        release_promotion_evidence = cls(
            attempt_id=attempt_id,
            accepted_at=accepted_at,
            predecessor_deployment_id=predecessor_deployment_id,
            verification=verification,
            rollback=rollback,
        )

        release_promotion_evidence.additional_properties = d
        return release_promotion_evidence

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
