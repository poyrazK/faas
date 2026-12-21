from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.ai_agent_trial_job_report_action import (
    AIAgentTrialJobReportAction,
    check_ai_agent_trial_job_report_action,
)
from ..models.ai_agent_trial_job_report_source import (
    AIAgentTrialJobReportSource,
    check_ai_agent_trial_job_report_source,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.ai_agent_trial_arm import AIAgentTrialArm


T = TypeVar("T", bound="AIAgentTrialJobReport")


@_attrs_define
class AIAgentTrialJobReport:
    source: AIAgentTrialJobReportSource
    action: AIAgentTrialJobReportAction
    calls: int
    control: AIAgentTrialArm
    """One arm of an agent trial with its target and progress."""
    candidate: AIAgentTrialArm
    """One arm of an agent trial with its target and progress."""
    stop: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        source: str = self.source

        action: str = self.action

        calls = self.calls

        control = self.control.to_dict()

        candidate = self.candidate.to_dict()

        stop = self.stop

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "source": source,
                "action": action,
                "calls": calls,
                "control": control,
                "candidate": candidate,
            }
        )
        if stop is not UNSET:
            field_dict["stop"] = stop

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.ai_agent_trial_arm import AIAgentTrialArm

        d = dict(src_dict)
        source = check_ai_agent_trial_job_report_source(d.pop("source"))

        action = check_ai_agent_trial_job_report_action(d.pop("action"))

        calls = d.pop("calls")

        control = AIAgentTrialArm.from_dict(d.pop("control"))

        candidate = AIAgentTrialArm.from_dict(d.pop("candidate"))

        stop = d.pop("stop", UNSET)

        ai_agent_trial_job_report = cls(
            source=source,
            action=action,
            calls=calls,
            control=control,
            candidate=candidate,
            stop=stop,
        )

        ai_agent_trial_job_report.additional_properties = d
        return ai_agent_trial_job_report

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
