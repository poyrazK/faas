from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.deployment_check_policy import DeploymentCheckPolicy


T = TypeVar("T", bound="DeploymentStageStateStagedGithubCheck")


@_attrs_define
class DeploymentStageStateStagedGithubCheck:
    """GitHub Actions requirement captured for this staged release."""

    repository: str
    repository_id: int
    installation_id: int
    branch: str
    selector: str | Unset = UNSET
    deployment_scoped: bool | Unset = UNSET
    deployment_selector: str | Unset = UNSET
    policy: DeploymentCheckPolicy | Unset = UNSET
    """The revisioned policy for jobs required on a staged release."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        repository = self.repository

        repository_id = self.repository_id

        installation_id = self.installation_id

        branch = self.branch

        selector = self.selector

        deployment_scoped = self.deployment_scoped

        deployment_selector = self.deployment_selector

        policy: dict[str, Any] | Unset = UNSET
        if not isinstance(self.policy, Unset):
            policy = self.policy.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "repository": repository,
                "repository_id": repository_id,
                "installation_id": installation_id,
                "branch": branch,
            }
        )
        if selector is not UNSET:
            field_dict["selector"] = selector
        if deployment_scoped is not UNSET:
            field_dict["deployment_scoped"] = deployment_scoped
        if deployment_selector is not UNSET:
            field_dict["deployment_selector"] = deployment_selector
        if policy is not UNSET:
            field_dict["policy"] = policy

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.deployment_check_policy import DeploymentCheckPolicy

        d = dict(src_dict)
        repository = d.pop("repository")

        repository_id = d.pop("repository_id")

        installation_id = d.pop("installation_id")

        branch = d.pop("branch")

        selector = d.pop("selector", UNSET)

        deployment_scoped = d.pop("deployment_scoped", UNSET)

        deployment_selector = d.pop("deployment_selector", UNSET)

        _policy = d.pop("policy", UNSET)
        policy: DeploymentCheckPolicy | Unset
        if isinstance(_policy, Unset):
            policy = UNSET
        else:
            policy = DeploymentCheckPolicy.from_dict(_policy)

        deployment_stage_state_staged_github_check = cls(
            repository=repository,
            repository_id=repository_id,
            installation_id=installation_id,
            branch=branch,
            selector=selector,
            deployment_scoped=deployment_scoped,
            deployment_selector=deployment_selector,
            policy=policy,
        )

        deployment_stage_state_staged_github_check.additional_properties = d
        return deployment_stage_state_staged_github_check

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
