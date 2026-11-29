from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="ExecutionPathHistoryStats")


@_attrs_define
class ExecutionPathHistoryStats:
    """Request counts and latency for one execution path over a window."""

    requests: int
    over_budget_min: int
    over_budget_max: int
    p95_ms: int | Unset = UNSET
    """Estimated 95th-percentile latency. Omitted when the histogram is empty."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        requests = self.requests

        over_budget_min = self.over_budget_min

        over_budget_max = self.over_budget_max

        p95_ms = self.p95_ms

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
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
        requests = d.pop("requests")

        over_budget_min = d.pop("over_budget_min")

        over_budget_max = d.pop("over_budget_max")

        p95_ms = d.pop("p95_ms", UNSET)

        execution_path_history_stats = cls(
            requests=requests,
            over_budget_min=over_budget_min,
            over_budget_max=over_budget_max,
            p95_ms=p95_ms,
        )

        execution_path_history_stats.additional_properties = d
        return execution_path_history_stats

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
