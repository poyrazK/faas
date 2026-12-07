from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.production_rollout_outcome_status import (
    ProductionRolloutOutcomeStatus,
    check_production_rollout_outcome_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.production_rollout_investigation import ProductionRolloutInvestigation
    from ..models.promotion_serving_verification import PromotionServingVerification


T = TypeVar("T", bound="ProductionRolloutHistoryEntry")


@_attrs_define
class ProductionRolloutHistoryEntry:
    status: ProductionRolloutOutcomeStatus
    deployment_id: UUID
    """Candidate from the recorded rollout."""
    predecessor_deployment_id: UUID
    promotion_attempt_id: str
    comparison_id: UUID
    finished_at: datetime.datetime
    """When the production rollout finished or aborted."""
    path: str
    """Original GET path."""
    release_path: str
    """Dashboard path for the recorded candidate."""
    attempt_path: str
    """Signed-in dashboard path for the exact promotion attempt."""
    verification: PromotionServingVerification | Unset = UNSET
    rollback_available: bool | Unset = UNSET
    """A guarded rollback may be reviewed while the failed candidate still serves production."""
    investigation: ProductionRolloutInvestigation | Unset = UNSET
    """One durable read-only investigation for an exact HTTP 5xx rollout attempt."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        deployment_id = str(self.deployment_id)

        predecessor_deployment_id = str(self.predecessor_deployment_id)

        promotion_attempt_id = self.promotion_attempt_id

        comparison_id = str(self.comparison_id)

        finished_at = self.finished_at.isoformat()

        path = self.path

        release_path = self.release_path

        attempt_path = self.attempt_path

        verification: dict[str, Any] | Unset = UNSET
        if not isinstance(self.verification, Unset):
            verification = self.verification.to_dict()

        rollback_available = self.rollback_available

        investigation: dict[str, Any] | Unset = UNSET
        if not isinstance(self.investigation, Unset):
            investigation = self.investigation.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "deployment_id": deployment_id,
                "predecessor_deployment_id": predecessor_deployment_id,
                "promotion_attempt_id": promotion_attempt_id,
                "comparison_id": comparison_id,
                "finished_at": finished_at,
                "path": path,
                "release_path": release_path,
                "attempt_path": attempt_path,
            }
        )
        if verification is not UNSET:
            field_dict["verification"] = verification
        if rollback_available is not UNSET:
            field_dict["rollback_available"] = rollback_available
        if investigation is not UNSET:
            field_dict["investigation"] = investigation

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.production_rollout_investigation import ProductionRolloutInvestigation
        from ..models.promotion_serving_verification import PromotionServingVerification

        d = dict(src_dict)
        status = check_production_rollout_outcome_status(d.pop("status"))

        deployment_id = UUID(d.pop("deployment_id"))

        predecessor_deployment_id = UUID(d.pop("predecessor_deployment_id"))

        promotion_attempt_id = d.pop("promotion_attempt_id")

        comparison_id = UUID(d.pop("comparison_id"))

        finished_at = datetime.datetime.fromisoformat(d.pop("finished_at"))

        path = d.pop("path")

        release_path = d.pop("release_path")

        attempt_path = d.pop("attempt_path")

        _verification = d.pop("verification", UNSET)
        verification: PromotionServingVerification | Unset
        if isinstance(_verification, Unset):
            verification = UNSET
        else:
            verification = PromotionServingVerification.from_dict(_verification)

        rollback_available = d.pop("rollback_available", UNSET)

        _investigation = d.pop("investigation", UNSET)
        investigation: ProductionRolloutInvestigation | Unset
        if isinstance(_investigation, Unset):
            investigation = UNSET
        else:
            investigation = ProductionRolloutInvestigation.from_dict(_investigation)

        production_rollout_history_entry = cls(
            status=status,
            deployment_id=deployment_id,
            predecessor_deployment_id=predecessor_deployment_id,
            promotion_attempt_id=promotion_attempt_id,
            comparison_id=comparison_id,
            finished_at=finished_at,
            path=path,
            release_path=release_path,
            attempt_path=attempt_path,
            verification=verification,
            rollback_available=rollback_available,
            investigation=investigation,
        )

        production_rollout_history_entry.additional_properties = d
        return production_rollout_history_entry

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
