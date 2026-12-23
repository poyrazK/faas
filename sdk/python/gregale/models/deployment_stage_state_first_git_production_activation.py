from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.deployment_stage_state_first_git_production_activation_status import (
    DeploymentStageStateFirstGitProductionActivationStatus,
    check_deployment_stage_state_first_git_production_activation_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.promotion_serving_verification import PromotionServingVerification


T = TypeVar("T", bound="DeploymentStageStateFirstGitProductionActivation")


@_attrs_define
class DeploymentStageStateFirstGitProductionActivation:
    """Saved state of the exact first release activation and its public response check."""

    account_id: UUID
    app_id: UUID
    app_slug: str
    deployment_id: UUID
    commit_sha: str
    path: str
    url: str
    status: DeploymentStageStateFirstGitProductionActivationStatus
    accepted_at: datetime.datetime
    next_check_at: datetime.datetime
    proof: PromotionServingVerification | Unset = UNSET
    """The observed production response and its serving deployment after promotion."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        account_id = str(self.account_id)

        app_id = str(self.app_id)

        app_slug = self.app_slug

        deployment_id = str(self.deployment_id)

        commit_sha = self.commit_sha

        path = self.path

        url = self.url

        status: str = self.status

        accepted_at = self.accepted_at.isoformat()

        next_check_at = self.next_check_at.isoformat()

        proof: dict[str, Any] | Unset = UNSET
        if not isinstance(self.proof, Unset):
            proof = self.proof.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "account_id": account_id,
                "app_id": app_id,
                "app_slug": app_slug,
                "deployment_id": deployment_id,
                "commit_sha": commit_sha,
                "path": path,
                "url": url,
                "status": status,
                "accepted_at": accepted_at,
                "next_check_at": next_check_at,
            }
        )
        if proof is not UNSET:
            field_dict["proof"] = proof

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.promotion_serving_verification import PromotionServingVerification

        d = dict(src_dict)
        account_id = UUID(d.pop("account_id"))

        app_id = UUID(d.pop("app_id"))

        app_slug = d.pop("app_slug")

        deployment_id = UUID(d.pop("deployment_id"))

        commit_sha = d.pop("commit_sha")

        path = d.pop("path")

        url = d.pop("url")

        status = check_deployment_stage_state_first_git_production_activation_status(d.pop("status"))

        accepted_at = datetime.datetime.fromisoformat(d.pop("accepted_at"))

        next_check_at = datetime.datetime.fromisoformat(d.pop("next_check_at"))

        _proof = d.pop("proof", UNSET)
        proof: PromotionServingVerification | Unset
        if isinstance(_proof, Unset):
            proof = UNSET
        else:
            proof = PromotionServingVerification.from_dict(_proof)

        deployment_stage_state_first_git_production_activation = cls(
            account_id=account_id,
            app_id=app_id,
            app_slug=app_slug,
            deployment_id=deployment_id,
            commit_sha=commit_sha,
            path=path,
            url=url,
            status=status,
            accepted_at=accepted_at,
            next_check_at=next_check_at,
            proof=proof,
        )

        deployment_stage_state_first_git_production_activation.additional_properties = d
        return deployment_stage_state_first_git_production_activation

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
