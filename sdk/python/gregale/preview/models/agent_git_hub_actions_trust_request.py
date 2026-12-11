from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="AgentGitHubActionsTrustRequest")


@_attrs_define
class AgentGitHubActionsTrustRequest:
    """The GitHub Actions workflow and branch whose runs may act as an agent key connection (ADR-20261211105719)."""

    repository: str
    """OWNER/NAME."""
    repository_id: int
    """GitHub's immutable repository id."""
    repository_owner_id: int
    """GitHub's immutable id of the repository's owner."""
    branch: str
    """The branch the workflow runs on, without `refs/heads/`."""
    workflow_path: str | Unset = UNSET
    """The workflow file. Default `.github/workflows/gregale-agent.yml`."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        repository = self.repository

        repository_id = self.repository_id

        repository_owner_id = self.repository_owner_id

        branch = self.branch

        workflow_path = self.workflow_path

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "repository": repository,
                "repository_id": repository_id,
                "repository_owner_id": repository_owner_id,
                "branch": branch,
            }
        )
        if workflow_path is not UNSET:
            field_dict["workflow_path"] = workflow_path

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        repository = d.pop("repository")

        repository_id = d.pop("repository_id")

        repository_owner_id = d.pop("repository_owner_id")

        branch = d.pop("branch")

        workflow_path = d.pop("workflow_path", UNSET)

        agent_git_hub_actions_trust_request = cls(
            repository=repository,
            repository_id=repository_id,
            repository_owner_id=repository_owner_id,
            branch=branch,
            workflow_path=workflow_path,
        )

        agent_git_hub_actions_trust_request.additional_properties = d
        return agent_git_hub_actions_trust_request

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
