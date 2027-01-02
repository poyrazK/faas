from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.hosted_agent_run_setup_state import HostedAgentRunSetupState, check_hosted_agent_run_setup_state
from ..types import UNSET, Unset

T = TypeVar("T", bound="HostedAgentRunSetup")


@_attrs_define
class HostedAgentRunSetup:
    """What the `setup` command of the run's agent prepared for it. A queued run whose setup is `preparing` starts when it
    is ready. Only reading one run returns it, and only for an agent with a setup.

    """

    state: HostedAgentRunSetupState
    """`deleted`: the run used it, and it is not stored any more."""
    log_tail: str | Unset = UNSET
    """The end of a failed setup's output."""
    files_not_kept: list[str] | Unset = UNSET
    """Files of the repository that the command changed. The run has them as they are in its commit."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        state: str = self.state

        log_tail = self.log_tail

        files_not_kept: list[str] | Unset = UNSET
        if not isinstance(self.files_not_kept, Unset):
            files_not_kept = self.files_not_kept

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "state": state,
            }
        )
        if log_tail is not UNSET:
            field_dict["log_tail"] = log_tail
        if files_not_kept is not UNSET:
            field_dict["files_not_kept"] = files_not_kept

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        state = check_hosted_agent_run_setup_state(d.pop("state"))

        log_tail = d.pop("log_tail", UNSET)

        files_not_kept = cast(list[str], d.pop("files_not_kept", UNSET))

        hosted_agent_run_setup = cls(
            state=state,
            log_tail=log_tail,
            files_not_kept=files_not_kept,
        )

        hosted_agent_run_setup.additional_properties = d
        return hosted_agent_run_setup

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
