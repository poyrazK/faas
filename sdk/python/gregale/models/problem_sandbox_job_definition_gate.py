from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.problem_sandbox_job_definition_gate_comparison_mode import (
    ProblemSandboxJobDefinitionGateComparisonMode,
    check_problem_sandbox_job_definition_gate_comparison_mode,
)
from ..models.problem_sandbox_job_definition_gate_mode import (
    ProblemSandboxJobDefinitionGateMode,
    check_problem_sandbox_job_definition_gate_mode,
)
from ..models.problem_sandbox_job_definition_gate_outcome import (
    ProblemSandboxJobDefinitionGateOutcome,
    check_problem_sandbox_job_definition_gate_outcome,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.problem_sandbox_job_definition_gate_checks_item import ProblemSandboxJobDefinitionGateChecksItem
    from ..models.problem_sandbox_job_definition_gate_matching import ProblemSandboxJobDefinitionGateMatching
    from ..models.sandbox_job_revision_summary import SandboxJobRevisionSummary


T = TypeVar("T", bound="ProblemSandboxJobDefinitionGate")


@_attrs_define
class ProblemSandboxJobDefinitionGate:
    """Evidence for a sandbox_job_promotion_blocked conflict. The active revision remains unchanged."""

    current: SandboxJobRevisionSummary
    """Retained execution counts and measurements for a single sandbox job revision."""
    baseline: SandboxJobRevisionSummary
    """Retained execution counts and measurements for a single sandbox job revision."""
    mode: ProblemSandboxJobDefinitionGateMode
    comparison_mode: ProblemSandboxJobDefinitionGateComparisonMode
    min_runs: int
    window: int
    comparable_pairs: int
    outcome: ProblemSandboxJobDefinitionGateOutcome
    reason: str
    checks: list[ProblemSandboxJobDefinitionGateChecksItem]
    matching: ProblemSandboxJobDefinitionGateMatching | Unset = UNSET
    """In matched mode the baseline summary includes only paired jobs. Any unmatched current job prevents
    evaluation."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        current = self.current.to_dict()

        baseline = self.baseline.to_dict()

        mode: str = self.mode

        comparison_mode: str = self.comparison_mode

        min_runs = self.min_runs

        window = self.window

        comparable_pairs = self.comparable_pairs

        outcome: str = self.outcome

        reason = self.reason

        checks = []
        for checks_item_data in self.checks:
            checks_item = checks_item_data.to_dict()
            checks.append(checks_item)

        matching: dict[str, Any] | Unset = UNSET
        if not isinstance(self.matching, Unset):
            matching = self.matching.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "current": current,
                "baseline": baseline,
                "mode": mode,
                "comparison_mode": comparison_mode,
                "min_runs": min_runs,
                "window": window,
                "comparable_pairs": comparable_pairs,
                "outcome": outcome,
                "reason": reason,
                "checks": checks,
            }
        )
        if matching is not UNSET:
            field_dict["matching"] = matching

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.problem_sandbox_job_definition_gate_checks_item import ProblemSandboxJobDefinitionGateChecksItem
        from ..models.problem_sandbox_job_definition_gate_matching import ProblemSandboxJobDefinitionGateMatching
        from ..models.sandbox_job_revision_summary import SandboxJobRevisionSummary

        d = dict(src_dict)
        current = SandboxJobRevisionSummary.from_dict(d.pop("current"))

        baseline = SandboxJobRevisionSummary.from_dict(d.pop("baseline"))

        mode = check_problem_sandbox_job_definition_gate_mode(d.pop("mode"))

        comparison_mode = check_problem_sandbox_job_definition_gate_comparison_mode(d.pop("comparison_mode"))

        min_runs = d.pop("min_runs")

        window = d.pop("window")

        comparable_pairs = d.pop("comparable_pairs")

        outcome = check_problem_sandbox_job_definition_gate_outcome(d.pop("outcome"))

        reason = d.pop("reason")

        checks = []
        _checks = d.pop("checks")
        for checks_item_data in _checks:
            checks_item = ProblemSandboxJobDefinitionGateChecksItem.from_dict(checks_item_data)

            checks.append(checks_item)

        _matching = d.pop("matching", UNSET)
        matching: ProblemSandboxJobDefinitionGateMatching | Unset
        if isinstance(_matching, Unset):
            matching = UNSET
        else:
            matching = ProblemSandboxJobDefinitionGateMatching.from_dict(_matching)

        problem_sandbox_job_definition_gate = cls(
            current=current,
            baseline=baseline,
            mode=mode,
            comparison_mode=comparison_mode,
            min_runs=min_runs,
            window=window,
            comparable_pairs=comparable_pairs,
            outcome=outcome,
            reason=reason,
            checks=checks,
            matching=matching,
        )

        problem_sandbox_job_definition_gate.additional_properties = d
        return problem_sandbox_job_definition_gate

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
