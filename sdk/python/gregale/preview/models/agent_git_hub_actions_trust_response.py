from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="AgentGitHubActionsTrustResponse")


@_attrs_define
class AgentGitHubActionsTrustResponse:
    """The GitHub Actions trust of a keyless agent connection (ADR-20261211105719)."""

    connection_id: str
    repository: str
    repository_id: int
    repository_owner_id: int
    workflow_path: str
    ref: str
    """refs/heads/<branch>."""
    audience: str
    """The aud the workflow requests its OIDC token for."""
    created_at: datetime.datetime
    updated_at: datetime.datetime
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        connection_id = self.connection_id

        repository = self.repository

        repository_id = self.repository_id

        repository_owner_id = self.repository_owner_id

        workflow_path = self.workflow_path

        ref = self.ref

        audience = self.audience

        created_at = self.created_at.isoformat()

        updated_at = self.updated_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "connection_id": connection_id,
                "repository": repository,
                "repository_id": repository_id,
                "repository_owner_id": repository_owner_id,
                "workflow_path": workflow_path,
                "ref": ref,
                "audience": audience,
                "created_at": created_at,
                "updated_at": updated_at,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        connection_id = d.pop("connection_id")

        repository = d.pop("repository")

        repository_id = d.pop("repository_id")

        repository_owner_id = d.pop("repository_owner_id")

        workflow_path = d.pop("workflow_path")

        ref = d.pop("ref")

        audience = d.pop("audience")

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        updated_at = datetime.datetime.fromisoformat(d.pop("updated_at"))

        agent_git_hub_actions_trust_response = cls(
            connection_id=connection_id,
            repository=repository,
            repository_id=repository_id,
            repository_owner_id=repository_owner_id,
            workflow_path=workflow_path,
            ref=ref,
            audience=audience,
            created_at=created_at,
            updated_at=updated_at,
        )

        agent_git_hub_actions_trust_response.additional_properties = d
        return agent_git_hub_actions_trust_response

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
