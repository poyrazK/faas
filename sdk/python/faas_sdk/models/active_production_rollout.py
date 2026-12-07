from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.active_production_rollout_scope import ActiveProductionRolloutScope, check_active_production_rollout_scope
from ..models.active_production_rollout_status import (
    ActiveProductionRolloutStatus,
    check_active_production_rollout_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.production_rollout_outcome import ProductionRolloutOutcome
    from ..models.release_comparison_evidence import ReleaseComparisonEvidence
    from ..models.release_traffic_snapshot import ReleaseTrafficSnapshot


T = TypeVar("T", bound="ActiveProductionRollout")


@_attrs_define
class ActiveProductionRollout:
    """The current production rollout with its authoritative candidate and progression."""

    app: str
    """Production app slug."""
    app_id: UUID
    """Exact app identity."""
    scope: ActiveProductionRolloutScope
    """Production deployment scope."""
    status: ActiveProductionRolloutStatus
    deployment_id: UUID | Unset = UNSET
    """Exact candidate deployment while active."""
    promotion_attempt_id: str | Unset = UNSET
    """Promotion attempt for the active candidate."""
    release_path: str | Unset = UNSET
    """Dashboard path for the exact candidate."""
    current_traffic: ReleaseTrafficSnapshot | Unset = UNSET
    """The observed production traffic weights for the releases in scope."""
    comparison: ReleaseComparisonEvidence | Unset = UNSET
    """Exact release and GET evidence for a comparison repair or saved preview rollout."""
    last_outcome: ProductionRolloutOutcome | Unset = UNSET
    """The retained terminal verdict and evidence for a production rollout attempt."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app = self.app

        app_id = str(self.app_id)

        scope: str = self.scope

        status: str = self.status

        deployment_id: str | Unset = UNSET
        if not isinstance(self.deployment_id, Unset):
            deployment_id = str(self.deployment_id)

        promotion_attempt_id = self.promotion_attempt_id

        release_path = self.release_path

        current_traffic: dict[str, Any] | Unset = UNSET
        if not isinstance(self.current_traffic, Unset):
            current_traffic = self.current_traffic.to_dict()

        comparison: dict[str, Any] | Unset = UNSET
        if not isinstance(self.comparison, Unset):
            comparison = self.comparison.to_dict()

        last_outcome: dict[str, Any] | Unset = UNSET
        if not isinstance(self.last_outcome, Unset):
            last_outcome = self.last_outcome.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app": app,
                "app_id": app_id,
                "scope": scope,
                "status": status,
            }
        )
        if deployment_id is not UNSET:
            field_dict["deployment_id"] = deployment_id
        if promotion_attempt_id is not UNSET:
            field_dict["promotion_attempt_id"] = promotion_attempt_id
        if release_path is not UNSET:
            field_dict["release_path"] = release_path
        if current_traffic is not UNSET:
            field_dict["current_traffic"] = current_traffic
        if comparison is not UNSET:
            field_dict["comparison"] = comparison
        if last_outcome is not UNSET:
            field_dict["last_outcome"] = last_outcome

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.production_rollout_outcome import ProductionRolloutOutcome
        from ..models.release_comparison_evidence import ReleaseComparisonEvidence
        from ..models.release_traffic_snapshot import ReleaseTrafficSnapshot

        d = dict(src_dict)
        app = d.pop("app")

        app_id = UUID(d.pop("app_id"))

        scope = check_active_production_rollout_scope(d.pop("scope"))

        status = check_active_production_rollout_status(d.pop("status"))

        _deployment_id = d.pop("deployment_id", UNSET)
        deployment_id: UUID | Unset
        if isinstance(_deployment_id, Unset):
            deployment_id = UNSET
        else:
            deployment_id = UUID(_deployment_id)

        promotion_attempt_id = d.pop("promotion_attempt_id", UNSET)

        release_path = d.pop("release_path", UNSET)

        _current_traffic = d.pop("current_traffic", UNSET)
        current_traffic: ReleaseTrafficSnapshot | Unset
        if isinstance(_current_traffic, Unset):
            current_traffic = UNSET
        else:
            current_traffic = ReleaseTrafficSnapshot.from_dict(_current_traffic)

        _comparison = d.pop("comparison", UNSET)
        comparison: ReleaseComparisonEvidence | Unset
        if isinstance(_comparison, Unset):
            comparison = UNSET
        else:
            comparison = ReleaseComparisonEvidence.from_dict(_comparison)

        _last_outcome = d.pop("last_outcome", UNSET)
        last_outcome: ProductionRolloutOutcome | Unset
        if isinstance(_last_outcome, Unset):
            last_outcome = UNSET
        else:
            last_outcome = ProductionRolloutOutcome.from_dict(_last_outcome)

        active_production_rollout = cls(
            app=app,
            app_id=app_id,
            scope=scope,
            status=status,
            deployment_id=deployment_id,
            promotion_attempt_id=promotion_attempt_id,
            release_path=release_path,
            current_traffic=current_traffic,
            comparison=comparison,
            last_outcome=last_outcome,
        )

        active_production_rollout.additional_properties = d
        return active_production_rollout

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
