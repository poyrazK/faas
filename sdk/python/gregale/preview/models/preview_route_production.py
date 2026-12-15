from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.deployment_promotion_receipt import DeploymentPromotionReceipt
    from ..models.rollback_operation import RollbackOperation
    from ..models.saved_preview_rollout import SavedPreviewRollout
    from ..models.staged_preview_route import StagedPreviewRoute


T = TypeVar("T", bound="PreviewRouteProduction")


@_attrs_define
class PreviewRouteProduction:
    """Production serving evidence associated with the verified preview route."""

    merge_commit_sha: str
    can_check: bool
    pull_request_url: str | Unset = UNSET
    check_id: str | Unset = UNSET
    promotion: DeploymentPromotionReceipt | Unset = UNSET
    """Immutable acceptance of a guarded traffic promotion or comparison canary start with optional timestamped
    serving verification."""
    rollback: RollbackOperation | Unset = UNSET
    """Durable progress of a rollback. A checked historical rollback reports its binding gates; a plain rollback
    (manual, dashboard, alert, or first-wake 5xx auto-rollback) reports preparing until its target serves (complete,
    with recovery_ms) or fails. This receipt grants no authority to reuse binding evidence or move traffic for
    another operation."""
    deployment_id: str | Unset = UNSET
    check: StagedPreviewRoute | Unset = UNSET
    """A saved preview comparison and its zero-traffic production candidate."""
    saved_rollout: SavedPreviewRollout | Unset = UNSET
    """A production rollout linked to an existing preview route comparison."""
    promotion_review_url: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        merge_commit_sha = self.merge_commit_sha

        can_check = self.can_check

        pull_request_url = self.pull_request_url

        check_id = self.check_id

        promotion: dict[str, Any] | Unset = UNSET
        if not isinstance(self.promotion, Unset):
            promotion = self.promotion.to_dict()

        rollback: dict[str, Any] | Unset = UNSET
        if not isinstance(self.rollback, Unset):
            rollback = self.rollback.to_dict()

        deployment_id = self.deployment_id

        check: dict[str, Any] | Unset = UNSET
        if not isinstance(self.check, Unset):
            check = self.check.to_dict()

        saved_rollout: dict[str, Any] | Unset = UNSET
        if not isinstance(self.saved_rollout, Unset):
            saved_rollout = self.saved_rollout.to_dict()

        promotion_review_url = self.promotion_review_url

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "merge_commit_sha": merge_commit_sha,
                "can_check": can_check,
            }
        )
        if pull_request_url is not UNSET:
            field_dict["pull_request_url"] = pull_request_url
        if check_id is not UNSET:
            field_dict["check_id"] = check_id
        if promotion is not UNSET:
            field_dict["promotion"] = promotion
        if rollback is not UNSET:
            field_dict["rollback"] = rollback
        if deployment_id is not UNSET:
            field_dict["deployment_id"] = deployment_id
        if check is not UNSET:
            field_dict["check"] = check
        if saved_rollout is not UNSET:
            field_dict["saved_rollout"] = saved_rollout
        if promotion_review_url is not UNSET:
            field_dict["promotion_review_url"] = promotion_review_url

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.deployment_promotion_receipt import DeploymentPromotionReceipt
        from ..models.rollback_operation import RollbackOperation
        from ..models.saved_preview_rollout import SavedPreviewRollout
        from ..models.staged_preview_route import StagedPreviewRoute

        d = dict(src_dict)
        merge_commit_sha = d.pop("merge_commit_sha")

        can_check = d.pop("can_check")

        pull_request_url = d.pop("pull_request_url", UNSET)

        check_id = d.pop("check_id", UNSET)

        _promotion = d.pop("promotion", UNSET)
        promotion: DeploymentPromotionReceipt | Unset
        if isinstance(_promotion, Unset):
            promotion = UNSET
        else:
            promotion = DeploymentPromotionReceipt.from_dict(_promotion)

        _rollback = d.pop("rollback", UNSET)
        rollback: RollbackOperation | Unset
        if isinstance(_rollback, Unset):
            rollback = UNSET
        else:
            rollback = RollbackOperation.from_dict(_rollback)

        deployment_id = d.pop("deployment_id", UNSET)

        _check = d.pop("check", UNSET)
        check: StagedPreviewRoute | Unset
        if isinstance(_check, Unset):
            check = UNSET
        else:
            check = StagedPreviewRoute.from_dict(_check)

        _saved_rollout = d.pop("saved_rollout", UNSET)
        saved_rollout: SavedPreviewRollout | Unset
        if isinstance(_saved_rollout, Unset):
            saved_rollout = UNSET
        else:
            saved_rollout = SavedPreviewRollout.from_dict(_saved_rollout)

        promotion_review_url = d.pop("promotion_review_url", UNSET)

        preview_route_production = cls(
            merge_commit_sha=merge_commit_sha,
            can_check=can_check,
            pull_request_url=pull_request_url,
            check_id=check_id,
            promotion=promotion,
            rollback=rollback,
            deployment_id=deployment_id,
            check=check,
            saved_rollout=saved_rollout,
            promotion_review_url=promotion_review_url,
        )

        preview_route_production.additional_properties = d
        return preview_route_production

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
