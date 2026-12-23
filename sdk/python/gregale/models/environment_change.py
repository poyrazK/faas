from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.environment_change_kind import EnvironmentChangeKind, check_environment_change_kind
from ..models.environment_change_state import EnvironmentChangeState, check_environment_change_state
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.environment_change_summary import EnvironmentChangeSummary


T = TypeVar("T", bound="EnvironmentChange")


@_attrs_define
class EnvironmentChange:
    """A change held in a protected project environment until an owner or admin of the organization decides it."""

    id: UUID
    project: str
    environment: str
    kind: EnvironmentChangeKind
    """deploy is a release staged with no traffic that starts once approved; rollback is a rollback to an earlier
    release that applies when the requester repeats it once approved, while the release it replaces still serves;
    config, scaling and routing are held requests (env/secrets/flags, scale, routes) that apply when the developer
    repeats them once approved."""
    state: EnvironmentChangeState
    requested_by: str
    created_at: datetime.datetime
    expires_at: datetime.datetime
    app: str | Unset = UNSET
    deployment: str | Unset = UNSET
    """The staged release a held deploy starts."""
    rollback_to: str | Unset = UNSET
    """The earlier release a held rollback restores."""
    summary: EnvironmentChangeSummary | Unset = UNSET
    """What the approver is shown, such as the release's source. Never a secret value."""
    decided_by: str | Unset = UNSET
    comment: str | Unset = UNSET
    decided_at: datetime.datetime | Unset = UNSET
    url: str | Unset = UNSET
    """The change's page, where an owner or admin decides it."""
    approve_command: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        project = self.project

        environment = self.environment

        kind: str = self.kind

        state: str = self.state

        requested_by = self.requested_by

        created_at = self.created_at.isoformat()

        expires_at = self.expires_at.isoformat()

        app = self.app

        deployment = self.deployment

        rollback_to = self.rollback_to

        summary: dict[str, Any] | Unset = UNSET
        if not isinstance(self.summary, Unset):
            summary = self.summary.to_dict()

        decided_by = self.decided_by

        comment = self.comment

        decided_at: str | Unset = UNSET
        if not isinstance(self.decided_at, Unset):
            decided_at = self.decided_at.isoformat()

        url = self.url

        approve_command = self.approve_command

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "project": project,
                "environment": environment,
                "kind": kind,
                "state": state,
                "requested_by": requested_by,
                "created_at": created_at,
                "expires_at": expires_at,
            }
        )
        if app is not UNSET:
            field_dict["app"] = app
        if deployment is not UNSET:
            field_dict["deployment"] = deployment
        if rollback_to is not UNSET:
            field_dict["rollback_to"] = rollback_to
        if summary is not UNSET:
            field_dict["summary"] = summary
        if decided_by is not UNSET:
            field_dict["decided_by"] = decided_by
        if comment is not UNSET:
            field_dict["comment"] = comment
        if decided_at is not UNSET:
            field_dict["decided_at"] = decided_at
        if url is not UNSET:
            field_dict["url"] = url
        if approve_command is not UNSET:
            field_dict["approve_command"] = approve_command

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.environment_change_summary import EnvironmentChangeSummary

        d = dict(src_dict)
        id = UUID(d.pop("id"))

        project = d.pop("project")

        environment = d.pop("environment")

        kind = check_environment_change_kind(d.pop("kind"))

        state = check_environment_change_state(d.pop("state"))

        requested_by = d.pop("requested_by")

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        expires_at = datetime.datetime.fromisoformat(d.pop("expires_at"))

        app = d.pop("app", UNSET)

        deployment = d.pop("deployment", UNSET)

        rollback_to = d.pop("rollback_to", UNSET)

        _summary = d.pop("summary", UNSET)
        summary: EnvironmentChangeSummary | Unset
        if isinstance(_summary, Unset):
            summary = UNSET
        else:
            summary = EnvironmentChangeSummary.from_dict(_summary)

        decided_by = d.pop("decided_by", UNSET)

        comment = d.pop("comment", UNSET)

        _decided_at = d.pop("decided_at", UNSET)
        decided_at: datetime.datetime | Unset
        if isinstance(_decided_at, Unset):
            decided_at = UNSET
        else:
            decided_at = datetime.datetime.fromisoformat(_decided_at)

        url = d.pop("url", UNSET)

        approve_command = d.pop("approve_command", UNSET)

        environment_change = cls(
            id=id,
            project=project,
            environment=environment,
            kind=kind,
            state=state,
            requested_by=requested_by,
            created_at=created_at,
            expires_at=expires_at,
            app=app,
            deployment=deployment,
            rollback_to=rollback_to,
            summary=summary,
            decided_by=decided_by,
            comment=comment,
            decided_at=decided_at,
            url=url,
            approve_command=approve_command,
        )

        environment_change.additional_properties = d
        return environment_change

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
