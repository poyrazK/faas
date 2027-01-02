from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.hosted_agent_run_script_state import HostedAgentRunScriptState, check_hosted_agent_run_script_state
from ..types import UNSET, Unset

T = TypeVar("T", bound="HostedAgentRunScript")


@_attrs_define
class HostedAgentRunScript:
    """The script the run follows in place of its agent's harness, as it was when the run was created. Only reading one run
    returns it.

    """

    name: str
    revision: int
    state: HostedAgentRunScriptState
    stopped_at_step: str | Unset = UNSET
    """The step at which a stopped script was. The run's outcome says why."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        name = self.name

        revision = self.revision

        state: str = self.state

        stopped_at_step = self.stopped_at_step

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "name": name,
                "revision": revision,
                "state": state,
            }
        )
        if stopped_at_step is not UNSET:
            field_dict["stopped_at_step"] = stopped_at_step

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        name = d.pop("name")

        revision = d.pop("revision")

        state = check_hosted_agent_run_script_state(d.pop("state"))

        stopped_at_step = d.pop("stopped_at_step", UNSET)

        hosted_agent_run_script = cls(
            name=name,
            revision=revision,
            state=state,
            stopped_at_step=stopped_at_step,
        )

        hosted_agent_run_script.additional_properties = d
        return hosted_agent_run_script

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
