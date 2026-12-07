from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.recover_rollout_request_action import (
    RecoverRolloutRequestAction,
    check_recover_rollout_request_action,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.app_release_review import AppReleaseReview
    from ..models.comparison_canary_abort_guard import ComparisonCanaryAbortGuard


T = TypeVar("T", bound="RecoverRolloutRequest")


@_attrs_define
class RecoverRolloutRequest:
    """Body for POST /v1/apps/{slug}/rollouts/recover. Closed-set `action` ∈ {advance, promote, abort}; `reason` is the
    operator-supplied free-text captured into the deployment_audit row's data payload.

    """

    action: RecoverRolloutRequestAction
    """The recovery action. `advance` requires the rollout to be stuck (>30 min in the same canary step); `promote`
    short-circuits the rollout to 100% / complete; `abort` flips rollout_state='aborted'."""
    expected_review: AppReleaseReview | Unset = UNSET
    """Atomic app configuration and serving-deployment identities used to fence release admission."""
    reason: str | Unset = UNSET
    """Operator-supplied reason (≤1024 chars). Lands verbatim in the deployment_audit row's data payload under the
    `reason` key."""
    deployment_id: UUID | Unset = UNSET
    """Exact active canary or service rollout to abort. Requires action abort and
    expected_predecessor_deployment_id; both are checked in the recovery transaction."""
    expected_predecessor_deployment_id: UUID | Unset = UNSET
    """Exact older live predecessor in the candidate scope. Canary recovery requires positive serving weight; a
    service handoff also accepts its retained zero-weight predecessor. Required with deployment_id. Enforced binding
    policies check this exact recipient before routing can change."""
    expected_step: int | Unset = UNSET
    """For advance and promote: the canary step the caller observed. The recovery is refused with
    canary_step_conflict when the running canary is at another step, and with 404 when no canary is running. Not
    allowed with abort or deployment_id."""
    comparison_abort: ComparisonCanaryAbortGuard | Unset = UNSET
    """Reviewed stage and positive candidate traffic on an exact balanced comparison canary."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        action: str = self.action

        expected_review: dict[str, Any] | Unset = UNSET
        if not isinstance(self.expected_review, Unset):
            expected_review = self.expected_review.to_dict()

        reason = self.reason

        deployment_id: str | Unset = UNSET
        if not isinstance(self.deployment_id, Unset):
            deployment_id = str(self.deployment_id)

        expected_predecessor_deployment_id: str | Unset = UNSET
        if not isinstance(self.expected_predecessor_deployment_id, Unset):
            expected_predecessor_deployment_id = str(self.expected_predecessor_deployment_id)

        expected_step = self.expected_step

        comparison_abort: dict[str, Any] | Unset = UNSET
        if not isinstance(self.comparison_abort, Unset):
            comparison_abort = self.comparison_abort.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "action": action,
            }
        )
        if expected_review is not UNSET:
            field_dict["expected_review"] = expected_review
        if reason is not UNSET:
            field_dict["reason"] = reason
        if deployment_id is not UNSET:
            field_dict["deployment_id"] = deployment_id
        if expected_predecessor_deployment_id is not UNSET:
            field_dict["expected_predecessor_deployment_id"] = expected_predecessor_deployment_id
        if expected_step is not UNSET:
            field_dict["expected_step"] = expected_step
        if comparison_abort is not UNSET:
            field_dict["comparison_abort"] = comparison_abort

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.app_release_review import AppReleaseReview
        from ..models.comparison_canary_abort_guard import ComparisonCanaryAbortGuard

        d = dict(src_dict)
        action = check_recover_rollout_request_action(d.pop("action"))

        _expected_review = d.pop("expected_review", UNSET)
        expected_review: AppReleaseReview | Unset
        if isinstance(_expected_review, Unset):
            expected_review = UNSET
        else:
            expected_review = AppReleaseReview.from_dict(_expected_review)

        reason = d.pop("reason", UNSET)

        _deployment_id = d.pop("deployment_id", UNSET)
        deployment_id: UUID | Unset
        if isinstance(_deployment_id, Unset):
            deployment_id = UNSET
        else:
            deployment_id = UUID(_deployment_id)

        _expected_predecessor_deployment_id = d.pop("expected_predecessor_deployment_id", UNSET)
        expected_predecessor_deployment_id: UUID | Unset
        if isinstance(_expected_predecessor_deployment_id, Unset):
            expected_predecessor_deployment_id = UNSET
        else:
            expected_predecessor_deployment_id = UUID(_expected_predecessor_deployment_id)

        expected_step = d.pop("expected_step", UNSET)

        _comparison_abort = d.pop("comparison_abort", UNSET)
        comparison_abort: ComparisonCanaryAbortGuard | Unset
        if isinstance(_comparison_abort, Unset):
            comparison_abort = UNSET
        else:
            comparison_abort = ComparisonCanaryAbortGuard.from_dict(_comparison_abort)

        recover_rollout_request = cls(
            action=action,
            expected_review=expected_review,
            reason=reason,
            deployment_id=deployment_id,
            expected_predecessor_deployment_id=expected_predecessor_deployment_id,
            expected_step=expected_step,
            comparison_abort=comparison_abort,
        )

        recover_rollout_request.additional_properties = d
        return recover_rollout_request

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
