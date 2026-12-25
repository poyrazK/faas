from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.hosted_agent_run_workspace_status import (
    HostedAgentRunWorkspaceStatus,
    check_hosted_agent_run_workspace_status,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="HostedAgentRunWorkspace")


@_attrs_define
class HostedAgentRunWorkspace:
    """Whether a finished run can be continued. Absent when its agent version does not set `keep_workspace`."""

    status: HostedAgentRunWorkspaceStatus
    reason: str | Unset = UNSET
    """Why the files were not kept, such as `too_large`."""
    bytes_: int | Unset = UNSET
    """Compressed size of the kept files."""
    session: bool | Unset = UNSET
    """The harness's conversation was kept, so a follow-up run resumes it."""
    expires_at: datetime.datetime | Unset = UNSET
    """When the kept files are deleted."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        reason = self.reason

        bytes_ = self.bytes_

        session = self.session

        expires_at: str | Unset = UNSET
        if not isinstance(self.expires_at, Unset):
            expires_at = self.expires_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
            }
        )
        if reason is not UNSET:
            field_dict["reason"] = reason
        if bytes_ is not UNSET:
            field_dict["bytes"] = bytes_
        if session is not UNSET:
            field_dict["session"] = session
        if expires_at is not UNSET:
            field_dict["expires_at"] = expires_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        status = check_hosted_agent_run_workspace_status(d.pop("status"))

        reason = d.pop("reason", UNSET)

        bytes_ = d.pop("bytes", UNSET)

        session = d.pop("session", UNSET)

        _expires_at = d.pop("expires_at", UNSET)
        expires_at: datetime.datetime | Unset
        if isinstance(_expires_at, Unset):
            expires_at = UNSET
        else:
            expires_at = datetime.datetime.fromisoformat(_expires_at)

        hosted_agent_run_workspace = cls(
            status=status,
            reason=reason,
            bytes_=bytes_,
            session=session,
            expires_at=expires_at,
        )

        hosted_agent_run_workspace.additional_properties = d
        return hosted_agent_run_workspace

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
