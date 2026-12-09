from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.comparison_repair_rollout import ComparisonRepairRollout
    from ..models.preview_production_handoff import PreviewProductionHandoff
    from ..models.production_repair_verification_target import ProductionRepairVerificationTarget
    from ..models.promotion_serving_verification import PromotionServingVerification
    from ..models.rollback_operation import RollbackOperation


T = TypeVar("T", bound="ProductionReplayRelease")


@_attrs_define
class ProductionReplayRelease:
    """The deployment and source revision linked to a replay repair."""

    status: str
    path: str
    """Original GET checked on the staged and production release."""
    target: ProductionRepairVerificationTarget
    """Check the original GET against the promoted merge of the exact repair PR. Supply one of from_promotion,
    from_incident, or from_comparison."""
    handoff: PreviewProductionHandoff
    """A verified preview and its proposed production release handoff."""
    deployment_id: UUID | Unset = UNSET
    promotion_attempt_id: str | Unset = UNSET
    verification: PromotionServingVerification | Unset = UNSET
    """The observed production response and its serving deployment after promotion."""
    rollout: ComparisonRepairRollout | Unset = _attrs_field(default=UNSET, kw_only=True)
    """Guarded production rollout progress for an approved comparison repair."""
    rollback_target_deployment_id: UUID | Unset = UNSET
    """Exact predecessor recorded by the failed comparison repair promotion."""
    rollback_available: bool | Unset = UNSET
    """The failed comparison repair still serves all traffic and has no accepted rollback. Review the rollback
    before applying."""
    rollback: RollbackOperation | Unset = UNSET
    """Durable progress of a rollback. A checked historical rollback reports its binding gates; a plain rollback
    (manual, dashboard, alert, or first-wake 5xx auto-rollback) reports preparing until its target serves (complete,
    with recovery_ms) or fails. This receipt grants no authority to reuse binding evidence or move traffic for
    another operation."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status = self.status

        path = self.path

        target = self.target.to_dict()

        handoff = self.handoff.to_dict()

        deployment_id: str | Unset = UNSET
        if not isinstance(self.deployment_id, Unset):
            deployment_id = str(self.deployment_id)

        promotion_attempt_id = self.promotion_attempt_id

        verification: dict[str, Any] | Unset = UNSET
        if not isinstance(self.verification, Unset):
            verification = self.verification.to_dict()

        rollout: dict[str, Any] | Unset = UNSET
        if not isinstance(self.rollout, Unset):
            rollout = self.rollout.to_dict()

        rollback_target_deployment_id: str | Unset = UNSET
        if not isinstance(self.rollback_target_deployment_id, Unset):
            rollback_target_deployment_id = str(self.rollback_target_deployment_id)

        rollback_available = self.rollback_available

        rollback: dict[str, Any] | Unset = UNSET
        if not isinstance(self.rollback, Unset):
            rollback = self.rollback.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "path": path,
                "target": target,
                "handoff": handoff,
            }
        )
        if deployment_id is not UNSET:
            field_dict["deployment_id"] = deployment_id
        if promotion_attempt_id is not UNSET:
            field_dict["promotion_attempt_id"] = promotion_attempt_id
        if verification is not UNSET:
            field_dict["verification"] = verification
        if rollout is not UNSET:
            field_dict["rollout"] = rollout
        if rollback_target_deployment_id is not UNSET:
            field_dict["rollback_target_deployment_id"] = rollback_target_deployment_id
        if rollback_available is not UNSET:
            field_dict["rollback_available"] = rollback_available
        if rollback is not UNSET:
            field_dict["rollback"] = rollback

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.comparison_repair_rollout import ComparisonRepairRollout
        from ..models.preview_production_handoff import PreviewProductionHandoff
        from ..models.production_repair_verification_target import ProductionRepairVerificationTarget
        from ..models.promotion_serving_verification import PromotionServingVerification
        from ..models.rollback_operation import RollbackOperation

        d = dict(src_dict)
        status = d.pop("status")

        path = d.pop("path")

        target = ProductionRepairVerificationTarget.from_dict(d.pop("target"))

        handoff = PreviewProductionHandoff.from_dict(d.pop("handoff"))

        _deployment_id = d.pop("deployment_id", UNSET)
        deployment_id: UUID | Unset
        if isinstance(_deployment_id, Unset):
            deployment_id = UNSET
        else:
            deployment_id = UUID(_deployment_id)

        promotion_attempt_id = d.pop("promotion_attempt_id", UNSET)

        _verification = d.pop("verification", UNSET)
        verification: PromotionServingVerification | Unset
        if isinstance(_verification, Unset):
            verification = UNSET
        else:
            verification = PromotionServingVerification.from_dict(_verification)

        _rollout = d.pop("rollout", UNSET)
        rollout: ComparisonRepairRollout | Unset
        if isinstance(_rollout, Unset):
            rollout = UNSET
        else:
            rollout = ComparisonRepairRollout.from_dict(_rollout)

        _rollback_target_deployment_id = d.pop("rollback_target_deployment_id", UNSET)
        rollback_target_deployment_id: UUID | Unset
        if isinstance(_rollback_target_deployment_id, Unset):
            rollback_target_deployment_id = UNSET
        else:
            rollback_target_deployment_id = UUID(_rollback_target_deployment_id)

        rollback_available = d.pop("rollback_available", UNSET)

        _rollback = d.pop("rollback", UNSET)
        rollback: RollbackOperation | Unset
        if isinstance(_rollback, Unset):
            rollback = UNSET
        else:
            rollback = RollbackOperation.from_dict(_rollback)

        production_replay_release = cls(
            status=status,
            path=path,
            target=target,
            handoff=handoff,
            deployment_id=deployment_id,
            promotion_attempt_id=promotion_attempt_id,
            verification=verification,
            rollout=rollout,
            rollback_target_deployment_id=rollback_target_deployment_id,
            rollback_available=rollback_available,
            rollback=rollback,
        )

        production_replay_release.additional_properties = d
        return production_replay_release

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
