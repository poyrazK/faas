from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="AgentActivityRun")


@_attrs_define
class AgentActivityRun:
    """The keyless CI run that made the request, from the GitHub Actions OIDC token it exchanged. Absent for requests made
    with the agent's key itself.

    """

    repository: str
    """The run's repository, owner/name."""
    workflow_ref: str
    """The workflow file and ref the run used."""
    ref: str
    """The branch the run ran on."""
    sha: str
    """The commit the run ran."""
    run_id: int
    """The GitHub Actions run ID."""
    run_attempt: int
    """The run's attempt, from 1."""
    url: str
    """The run attempt on GitHub."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        repository = self.repository

        workflow_ref = self.workflow_ref

        ref = self.ref

        sha = self.sha

        run_id = self.run_id

        run_attempt = self.run_attempt

        url = self.url

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "repository": repository,
                "workflow_ref": workflow_ref,
                "ref": ref,
                "sha": sha,
                "run_id": run_id,
                "run_attempt": run_attempt,
                "url": url,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        repository = d.pop("repository")

        workflow_ref = d.pop("workflow_ref")

        ref = d.pop("ref")

        sha = d.pop("sha")

        run_id = d.pop("run_id")

        run_attempt = d.pop("run_attempt")

        url = d.pop("url")

        agent_activity_run = cls(
            repository=repository,
            workflow_ref=workflow_ref,
            ref=ref,
            sha=sha,
            run_id=run_id,
            run_attempt=run_attempt,
            url=url,
        )

        agent_activity_run.additional_properties = d
        return agent_activity_run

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
