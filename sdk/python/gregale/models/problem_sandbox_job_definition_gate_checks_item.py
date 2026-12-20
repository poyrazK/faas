from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.problem_sandbox_job_definition_gate_checks_item_outcome import (
    ProblemSandboxJobDefinitionGateChecksItemOutcome,
    check_problem_sandbox_job_definition_gate_checks_item_outcome,
)
from ..models.problem_sandbox_job_definition_gate_checks_item_unit import (
    ProblemSandboxJobDefinitionGateChecksItemUnit,
    check_problem_sandbox_job_definition_gate_checks_item_unit,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="ProblemSandboxJobDefinitionGateChecksItem")


@_attrs_define
class ProblemSandboxJobDefinitionGateChecksItem:
    metric: str
    unit: ProblemSandboxJobDefinitionGateChecksItemUnit
    limit: int
    outcome: ProblemSandboxJobDefinitionGateChecksItemOutcome
    reason: str
    observed: float | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        metric = self.metric

        unit: str = self.unit

        limit = self.limit

        outcome: str = self.outcome

        reason = self.reason

        observed = self.observed

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "metric": metric,
                "unit": unit,
                "limit": limit,
                "outcome": outcome,
                "reason": reason,
            }
        )
        if observed is not UNSET:
            field_dict["observed"] = observed

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        metric = d.pop("metric")

        unit = check_problem_sandbox_job_definition_gate_checks_item_unit(d.pop("unit"))

        limit = d.pop("limit")

        outcome = check_problem_sandbox_job_definition_gate_checks_item_outcome(d.pop("outcome"))

        reason = d.pop("reason")

        observed = d.pop("observed", UNSET)

        problem_sandbox_job_definition_gate_checks_item = cls(
            metric=metric,
            unit=unit,
            limit=limit,
            outcome=outcome,
            reason=reason,
            observed=observed,
        )

        problem_sandbox_job_definition_gate_checks_item.additional_properties = d
        return problem_sandbox_job_definition_gate_checks_item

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
