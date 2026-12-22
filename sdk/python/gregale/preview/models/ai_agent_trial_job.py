from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.ai_agent_trial_job_state import AIAgentTrialJobState, check_ai_agent_trial_job_state
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.ai_agent_trial_job_plan import AIAgentTrialJobPlan
    from ..models.ai_agent_trial_job_report import AIAgentTrialJobReport


T = TypeVar("T", bound="AIAgentTrialJob")


@_attrs_define
class AIAgentTrialJob:
    """Prepared agent trial and its arms."""

    state: AIAgentTrialJobState
    plan: AIAgentTrialJobPlan
    stale: bool | Unset = UNSET
    report: AIAgentTrialJobReport | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        state: str = self.state

        plan = self.plan.to_dict()

        stale = self.stale

        report: dict[str, Any] | Unset = UNSET
        if not isinstance(self.report, Unset):
            report = self.report.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "state": state,
                "plan": plan,
            }
        )
        if stale is not UNSET:
            field_dict["stale"] = stale
        if report is not UNSET:
            field_dict["report"] = report

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.ai_agent_trial_job_plan import AIAgentTrialJobPlan
        from ..models.ai_agent_trial_job_report import AIAgentTrialJobReport

        d = dict(src_dict)
        state = check_ai_agent_trial_job_state(d.pop("state"))

        plan = AIAgentTrialJobPlan.from_dict(d.pop("plan"))

        stale = d.pop("stale", UNSET)

        _report = d.pop("report", UNSET)
        report: AIAgentTrialJobReport | Unset
        if isinstance(_report, Unset):
            report = UNSET
        else:
            report = AIAgentTrialJobReport.from_dict(_report)

        ai_agent_trial_job = cls(
            state=state,
            plan=plan,
            stale=stale,
            report=report,
        )

        ai_agent_trial_job.additional_properties = d
        return ai_agent_trial_job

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
