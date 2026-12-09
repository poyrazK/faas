from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_automation import ReleaseAutomation
    from ..models.release_comparison_evidence import ReleaseComparisonEvidence
    from ..models.release_git_hub_production_check import ReleaseGitHubProductionCheck
    from ..models.release_next_action import ReleaseNextAction
    from ..models.release_promotion_evidence import ReleasePromotionEvidence
    from ..models.release_staging_evidence import ReleaseStagingEvidence
    from ..models.release_traffic_snapshot import ReleaseTrafficSnapshot


T = TypeVar("T", bound="ReleaseEvidence")


@_attrs_define
class ReleaseEvidence:
    """Release checks and a separate snapshot of current traffic for a public HTTP app's default production scope."""

    app: str
    app_id: UUID
    approval_state: str | Unset = UNSET
    staging: ReleaseStagingEvidence | Unset = UNSET
    """Saved checks and candidate data for a zero-traffic staged deployment."""
    current_traffic: ReleaseTrafficSnapshot | Unset = UNSET
    """The observed production traffic weights for the releases in scope."""
    promotion: ReleasePromotionEvidence | Unset = UNSET
    """The most recent accepted guarded promotion for this exact deployment, with its recorded observations."""
    automation: ReleaseAutomation | Unset = UNSET
    """An app’s automatic promotion policy and its current progress."""
    github_production_check: ReleaseGitHubProductionCheck | Unset = UNSET
    """The GitHub check associated with verification of a production release."""
    next_action: ReleaseNextAction | Unset = UNSET
    """Suggested review or verification. Reading the action has no side effects."""
    comparison_repair: ReleaseComparisonEvidence | Unset = UNSET
    """Exact release and GET evidence for a comparison repair or saved preview rollout."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app = self.app

        app_id = str(self.app_id)

        approval_state = self.approval_state

        staging: dict[str, Any] | Unset = UNSET
        if not isinstance(self.staging, Unset):
            staging = self.staging.to_dict()

        current_traffic: dict[str, Any] | Unset = UNSET
        if not isinstance(self.current_traffic, Unset):
            current_traffic = self.current_traffic.to_dict()

        promotion: dict[str, Any] | Unset = UNSET
        if not isinstance(self.promotion, Unset):
            promotion = self.promotion.to_dict()

        automation: dict[str, Any] | Unset = UNSET
        if not isinstance(self.automation, Unset):
            automation = self.automation.to_dict()

        github_production_check: dict[str, Any] | Unset = UNSET
        if not isinstance(self.github_production_check, Unset):
            github_production_check = self.github_production_check.to_dict()

        next_action: dict[str, Any] | Unset = UNSET
        if not isinstance(self.next_action, Unset):
            next_action = self.next_action.to_dict()

        comparison_repair: dict[str, Any] | Unset = UNSET
        if not isinstance(self.comparison_repair, Unset):
            comparison_repair = self.comparison_repair.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app": app,
                "app_id": app_id,
            }
        )
        if approval_state is not UNSET:
            field_dict["approval_state"] = approval_state
        if staging is not UNSET:
            field_dict["staging"] = staging
        if current_traffic is not UNSET:
            field_dict["current_traffic"] = current_traffic
        if promotion is not UNSET:
            field_dict["promotion"] = promotion
        if automation is not UNSET:
            field_dict["automation"] = automation
        if github_production_check is not UNSET:
            field_dict["github_production_check"] = github_production_check
        if next_action is not UNSET:
            field_dict["next_action"] = next_action
        if comparison_repair is not UNSET:
            field_dict["comparison_repair"] = comparison_repair

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_automation import ReleaseAutomation
        from ..models.release_comparison_evidence import ReleaseComparisonEvidence
        from ..models.release_git_hub_production_check import ReleaseGitHubProductionCheck
        from ..models.release_next_action import ReleaseNextAction
        from ..models.release_promotion_evidence import ReleasePromotionEvidence
        from ..models.release_staging_evidence import ReleaseStagingEvidence
        from ..models.release_traffic_snapshot import ReleaseTrafficSnapshot

        d = dict(src_dict)
        app = d.pop("app")

        app_id = UUID(d.pop("app_id"))

        approval_state = d.pop("approval_state", UNSET)

        _staging = d.pop("staging", UNSET)
        staging: ReleaseStagingEvidence | Unset
        if isinstance(_staging, Unset):
            staging = UNSET
        else:
            staging = ReleaseStagingEvidence.from_dict(_staging)

        _current_traffic = d.pop("current_traffic", UNSET)
        current_traffic: ReleaseTrafficSnapshot | Unset
        if isinstance(_current_traffic, Unset):
            current_traffic = UNSET
        else:
            current_traffic = ReleaseTrafficSnapshot.from_dict(_current_traffic)

        _promotion = d.pop("promotion", UNSET)
        promotion: ReleasePromotionEvidence | Unset
        if isinstance(_promotion, Unset):
            promotion = UNSET
        else:
            promotion = ReleasePromotionEvidence.from_dict(_promotion)

        _automation = d.pop("automation", UNSET)
        automation: ReleaseAutomation | Unset
        if isinstance(_automation, Unset):
            automation = UNSET
        else:
            automation = ReleaseAutomation.from_dict(_automation)

        _github_production_check = d.pop("github_production_check", UNSET)
        github_production_check: ReleaseGitHubProductionCheck | Unset
        if isinstance(_github_production_check, Unset):
            github_production_check = UNSET
        else:
            github_production_check = ReleaseGitHubProductionCheck.from_dict(_github_production_check)

        _next_action = d.pop("next_action", UNSET)
        next_action: ReleaseNextAction | Unset
        if isinstance(_next_action, Unset):
            next_action = UNSET
        else:
            next_action = ReleaseNextAction.from_dict(_next_action)

        _comparison_repair = d.pop("comparison_repair", UNSET)
        comparison_repair: ReleaseComparisonEvidence | Unset
        if isinstance(_comparison_repair, Unset):
            comparison_repair = UNSET
        else:
            comparison_repair = ReleaseComparisonEvidence.from_dict(_comparison_repair)

        release_evidence = cls(
            app=app,
            app_id=app_id,
            approval_state=approval_state,
            staging=staging,
            current_traffic=current_traffic,
            promotion=promotion,
            automation=automation,
            github_production_check=github_production_check,
            next_action=next_action,
            comparison_repair=comparison_repair,
        )

        release_evidence.additional_properties = d
        return release_evidence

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
