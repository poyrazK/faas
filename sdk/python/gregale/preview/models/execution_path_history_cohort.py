from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.execution_path_history_cohort_path import (
    ExecutionPathHistoryCohortPath,
    check_execution_path_history_cohort_path,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="ExecutionPathHistoryCohort")


@_attrs_define
class ExecutionPathHistoryCohort:
    """Requests that took one execution path in a window."""

    path: ExecutionPathHistoryCohortPath
    requests: int
    over_budget_min: int
    over_budget_max: int
    p95_ms: int | Unset = UNSET
    """Estimated 95th-percentile latency of this cohort. Omitted when the histogram is empty."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        path: str = self.path

        requests = self.requests

        over_budget_min = self.over_budget_min

        over_budget_max = self.over_budget_max

        p95_ms = self.p95_ms

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "path": path,
                "requests": requests,
                "over_budget_min": over_budget_min,
                "over_budget_max": over_budget_max,
            }
        )
        if p95_ms is not UNSET:
            field_dict["p95_ms"] = p95_ms

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        path = check_execution_path_history_cohort_path(d.pop("path"))

        requests = d.pop("requests")

        over_budget_min = d.pop("over_budget_min")

        over_budget_max = d.pop("over_budget_max")

        p95_ms = d.pop("p95_ms", UNSET)

        execution_path_history_cohort = cls(
            path=path,
            requests=requests,
            over_budget_min=over_budget_min,
            over_budget_max=over_budget_max,
            p95_ms=p95_ms,
        )

        execution_path_history_cohort.additional_properties = d
        return execution_path_history_cohort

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
