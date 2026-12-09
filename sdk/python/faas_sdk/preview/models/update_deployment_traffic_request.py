from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.app_release_review import AppReleaseReview
    from ..models.event_loss_promotion_policy import EventLossPromotionPolicy
    from ..models.mcp_readiness_expectation import MCPReadinessExpectation
    from ..models.production_repair_verification_target import ProductionRepairVerificationTarget
    from ..models.staged_preview_promotion import StagedPreviewPromotion
    from ..models.update_deployment_traffic_request_expected_mcp_access_policy import (
        UpdateDeploymentTrafficRequestExpectedMcpAccessPolicy,
    )
    from ..models.update_deployment_traffic_request_expected_traffic import (
        UpdateDeploymentTrafficRequestExpectedTraffic,
    )


T = TypeVar("T", bound="UpdateDeploymentTrafficRequest")


@_attrs_define
class UpdateDeploymentTrafficRequest:
    """Body for PATCH /v1/deployments/{id}/traffic. Optionally require a particular live sibling to remain the sole 100%
    serving deployment when the update commits.

    """

    traffic_percent: int
    """Per-deployment traffic-split weight. 0 = no traffic (used during rollback). 100 = sole live deployment."""
    staged_preview_route: StagedPreviewPromotion | Unset = UNSET
    """Preview comparison evidence that a staged promotion must match."""
    event_loss_policy: EventLossPromotionPolicy | Unset = UNSET
    """Opt-in retained-event check at the production traffic write. The proposed subscription set comes from the
    target deployment."""
    expected_review: AppReleaseReview | Unset = UNSET
    """Atomic app configuration and serving-deployment identities used to fence release admission."""
    expected_serving_deployment_id: str | Unset = UNSET
    """Optional 32-hex or dashed deployment id. An explicit empty string requires no live sibling with positive
    traffic, for guarded first deployment promotion. If the condition changes at the transaction boundary, the
    update returns 409 traffic_serving_changed without changing traffic."""
    expected_traffic: UpdateDeploymentTrafficRequestExpectedTraffic | Unset = UNSET
    """Optional split the change was planned from: every live release in the deployment's environment with positive
    traffic, keyed by deployment id, mapped to its percent (1-100, summing to 100, at most 100 releases). If the
    split differs at the transaction boundary, the update returns 409 traffic_serving_changed without changing
    traffic. Cannot be combined with expected_serving_deployment_id or expected_review."""
    expected_mcp_readiness: MCPReadinessExpectation | Unset = UNSET
    """Exact fresh role observations required in the traffic transaction, independently of emergency overrides.
    Mismatches return 409 without changing traffic."""
    expected_mcp_access_policy: UpdateDeploymentTrafficRequestExpectedMcpAccessPolicy | Unset = UNSET
    """Optional account-wide stored MCP policy condition, checked in the traffic transaction. Changed overlapping
    JWT rules return 409 mcp_access_policy_changed without changing traffic. When account_revision is supplied, the
    transaction also requires the unchanged account revision and fresh replay from every currently registered
    serving gateway. Gateway evidence is a database snapshot at admission, not runtime authorization or a lease on
    fleet membership."""
    incident_repair: ProductionRepairVerificationTarget | Unset = UNSET
    """Check the original GET against the promoted merge of the exact repair PR. Supply one of from_promotion,
    from_incident, or from_comparison."""
    comparison_repair: ProductionRepairVerificationTarget | Unset = UNSET
    """Check the original GET against the promoted merge of the exact repair PR. Supply one of from_promotion,
    from_incident, or from_comparison."""
    promotion_repair: ProductionRepairVerificationTarget | Unset = UNSET
    """Check the original GET against the promoted merge of the exact repair PR. Supply one of from_promotion,
    from_incident, or from_comparison."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        traffic_percent = self.traffic_percent

        staged_preview_route: dict[str, Any] | Unset = UNSET
        if not isinstance(self.staged_preview_route, Unset):
            staged_preview_route = self.staged_preview_route.to_dict()

        event_loss_policy: dict[str, Any] | Unset = UNSET
        if not isinstance(self.event_loss_policy, Unset):
            event_loss_policy = self.event_loss_policy.to_dict()

        expected_review: dict[str, Any] | Unset = UNSET
        if not isinstance(self.expected_review, Unset):
            expected_review = self.expected_review.to_dict()

        expected_serving_deployment_id = self.expected_serving_deployment_id

        expected_traffic: dict[str, Any] | Unset = UNSET
        if not isinstance(self.expected_traffic, Unset):
            expected_traffic = self.expected_traffic.to_dict()

        expected_mcp_readiness: dict[str, Any] | Unset = UNSET
        if not isinstance(self.expected_mcp_readiness, Unset):
            expected_mcp_readiness = self.expected_mcp_readiness.to_dict()

        expected_mcp_access_policy: dict[str, Any] | Unset = UNSET
        if not isinstance(self.expected_mcp_access_policy, Unset):
            expected_mcp_access_policy = self.expected_mcp_access_policy.to_dict()

        incident_repair: dict[str, Any] | Unset = UNSET
        if not isinstance(self.incident_repair, Unset):
            incident_repair = self.incident_repair.to_dict()

        comparison_repair: dict[str, Any] | Unset = UNSET
        if not isinstance(self.comparison_repair, Unset):
            comparison_repair = self.comparison_repair.to_dict()

        promotion_repair: dict[str, Any] | Unset = UNSET
        if not isinstance(self.promotion_repair, Unset):
            promotion_repair = self.promotion_repair.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "traffic_percent": traffic_percent,
            }
        )
        if staged_preview_route is not UNSET:
            field_dict["staged_preview_route"] = staged_preview_route
        if event_loss_policy is not UNSET:
            field_dict["event_loss_policy"] = event_loss_policy
        if expected_review is not UNSET:
            field_dict["expected_review"] = expected_review
        if expected_serving_deployment_id is not UNSET:
            field_dict["expected_serving_deployment_id"] = expected_serving_deployment_id
        if expected_traffic is not UNSET:
            field_dict["expected_traffic"] = expected_traffic
        if expected_mcp_readiness is not UNSET:
            field_dict["expected_mcp_readiness"] = expected_mcp_readiness
        if expected_mcp_access_policy is not UNSET:
            field_dict["expected_mcp_access_policy"] = expected_mcp_access_policy
        if incident_repair is not UNSET:
            field_dict["incident_repair"] = incident_repair
        if comparison_repair is not UNSET:
            field_dict["comparison_repair"] = comparison_repair
        if promotion_repair is not UNSET:
            field_dict["promotion_repair"] = promotion_repair

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.app_release_review import AppReleaseReview
        from ..models.event_loss_promotion_policy import EventLossPromotionPolicy
        from ..models.mcp_readiness_expectation import MCPReadinessExpectation
        from ..models.production_repair_verification_target import ProductionRepairVerificationTarget
        from ..models.staged_preview_promotion import StagedPreviewPromotion
        from ..models.update_deployment_traffic_request_expected_mcp_access_policy import (
            UpdateDeploymentTrafficRequestExpectedMcpAccessPolicy,
        )
        from ..models.update_deployment_traffic_request_expected_traffic import (
            UpdateDeploymentTrafficRequestExpectedTraffic,
        )

        d = dict(src_dict)
        traffic_percent = d.pop("traffic_percent")

        _staged_preview_route = d.pop("staged_preview_route", UNSET)
        staged_preview_route: StagedPreviewPromotion | Unset
        if isinstance(_staged_preview_route, Unset):
            staged_preview_route = UNSET
        else:
            staged_preview_route = StagedPreviewPromotion.from_dict(_staged_preview_route)

        _event_loss_policy = d.pop("event_loss_policy", UNSET)
        event_loss_policy: EventLossPromotionPolicy | Unset
        if isinstance(_event_loss_policy, Unset):
            event_loss_policy = UNSET
        else:
            event_loss_policy = EventLossPromotionPolicy.from_dict(_event_loss_policy)

        _expected_review = d.pop("expected_review", UNSET)
        expected_review: AppReleaseReview | Unset
        if isinstance(_expected_review, Unset):
            expected_review = UNSET
        else:
            expected_review = AppReleaseReview.from_dict(_expected_review)

        expected_serving_deployment_id = d.pop("expected_serving_deployment_id", UNSET)

        _expected_traffic = d.pop("expected_traffic", UNSET)
        expected_traffic: UpdateDeploymentTrafficRequestExpectedTraffic | Unset
        if isinstance(_expected_traffic, Unset):
            expected_traffic = UNSET
        else:
            expected_traffic = UpdateDeploymentTrafficRequestExpectedTraffic.from_dict(_expected_traffic)

        _expected_mcp_readiness = d.pop("expected_mcp_readiness", UNSET)
        expected_mcp_readiness: MCPReadinessExpectation | Unset
        if isinstance(_expected_mcp_readiness, Unset):
            expected_mcp_readiness = UNSET
        else:
            expected_mcp_readiness = MCPReadinessExpectation.from_dict(_expected_mcp_readiness)

        _expected_mcp_access_policy = d.pop("expected_mcp_access_policy", UNSET)
        expected_mcp_access_policy: UpdateDeploymentTrafficRequestExpectedMcpAccessPolicy | Unset
        if isinstance(_expected_mcp_access_policy, Unset):
            expected_mcp_access_policy = UNSET
        else:
            expected_mcp_access_policy = UpdateDeploymentTrafficRequestExpectedMcpAccessPolicy.from_dict(
                _expected_mcp_access_policy
            )

        _incident_repair = d.pop("incident_repair", UNSET)
        incident_repair: ProductionRepairVerificationTarget | Unset
        if isinstance(_incident_repair, Unset):
            incident_repair = UNSET
        else:
            incident_repair = ProductionRepairVerificationTarget.from_dict(_incident_repair)

        _comparison_repair = d.pop("comparison_repair", UNSET)
        comparison_repair: ProductionRepairVerificationTarget | Unset
        if isinstance(_comparison_repair, Unset):
            comparison_repair = UNSET
        else:
            comparison_repair = ProductionRepairVerificationTarget.from_dict(_comparison_repair)

        _promotion_repair = d.pop("promotion_repair", UNSET)
        promotion_repair: ProductionRepairVerificationTarget | Unset
        if isinstance(_promotion_repair, Unset):
            promotion_repair = UNSET
        else:
            promotion_repair = ProductionRepairVerificationTarget.from_dict(_promotion_repair)

        update_deployment_traffic_request = cls(
            traffic_percent=traffic_percent,
            staged_preview_route=staged_preview_route,
            event_loss_policy=event_loss_policy,
            expected_review=expected_review,
            expected_serving_deployment_id=expected_serving_deployment_id,
            expected_traffic=expected_traffic,
            expected_mcp_readiness=expected_mcp_readiness,
            expected_mcp_access_policy=expected_mcp_access_policy,
            incident_repair=incident_repair,
            comparison_repair=comparison_repair,
            promotion_repair=promotion_repair,
        )

        update_deployment_traffic_request.additional_properties = d
        return update_deployment_traffic_request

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
