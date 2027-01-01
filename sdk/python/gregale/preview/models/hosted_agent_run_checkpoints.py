from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.hosted_agent_run_checkpoints_stopped import (
    HostedAgentRunCheckpointsStopped,
    check_hosted_agent_run_checkpoints_stopped,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="HostedAgentRunCheckpoints")


@_attrs_define
class HostedAgentRunCheckpoints:
    """The steps a run can be taken back to with `from_step`. Only reading one run returns it, and only when its agent
    version sets `checkpoints`.

    """

    steps: list[int]
    """Model calls, numbered from 1; 0 is the run's start."""
    stopped: HostedAgentRunCheckpointsStopped | Unset = UNSET
    """Why the run took no more checkpoints before it ended."""
    expires_at: datetime.datetime | Unset = UNSET
    """When the steps are deleted."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        steps = self.steps

        stopped: str | Unset = UNSET
        if not isinstance(self.stopped, Unset):
            stopped = self.stopped

        expires_at: str | Unset = UNSET
        if not isinstance(self.expires_at, Unset):
            expires_at = self.expires_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "steps": steps,
            }
        )
        if stopped is not UNSET:
            field_dict["stopped"] = stopped
        if expires_at is not UNSET:
            field_dict["expires_at"] = expires_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        steps = cast(list[int], d.pop("steps"))

        _stopped = d.pop("stopped", UNSET)
        stopped: HostedAgentRunCheckpointsStopped | Unset
        if isinstance(_stopped, Unset):
            stopped = UNSET
        else:
            stopped = check_hosted_agent_run_checkpoints_stopped(_stopped)

        _expires_at = d.pop("expires_at", UNSET)
        expires_at: datetime.datetime | Unset
        if isinstance(_expires_at, Unset):
            expires_at = UNSET
        else:
            expires_at = datetime.datetime.fromisoformat(_expires_at)

        hosted_agent_run_checkpoints = cls(
            steps=steps,
            stopped=stopped,
            expires_at=expires_at,
        )

        hosted_agent_run_checkpoints.additional_properties = d
        return hosted_agent_run_checkpoints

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
