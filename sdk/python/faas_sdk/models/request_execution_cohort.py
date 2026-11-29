from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.request_execution_cohort_path import RequestExecutionCohortPath, check_request_execution_cohort_path
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.request_execution_timing import RequestExecutionTiming


T = TypeVar("T", bound="RequestExecutionCohort")


@_attrs_define
class RequestExecutionCohort:
    """Requests in a window that took one execution path."""

    path: RequestExecutionCohortPath
    requests: int
    over_budget: int
    p95_ms: int
    observed_wakes: int
    p95_wake_wait_ms: int | Unset = UNSET
    """Per-request admission wait p95. Present for observed wake cohorts."""
    example_wake_id: UUID | Unset = UNSET
    wake_wait: RequestExecutionTiming | Unset = UNSET
    """Weighted p95 and coverage for requests with this measured stage."""
    guest_execution: RequestExecutionTiming | Unset = UNSET
    """Weighted p95 and coverage for requests with this measured stage."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        path: str = self.path

        requests = self.requests

        over_budget = self.over_budget

        p95_ms = self.p95_ms

        observed_wakes = self.observed_wakes

        p95_wake_wait_ms = self.p95_wake_wait_ms

        example_wake_id: str | Unset = UNSET
        if not isinstance(self.example_wake_id, Unset):
            example_wake_id = str(self.example_wake_id)

        wake_wait: dict[str, Any] | Unset = UNSET
        if not isinstance(self.wake_wait, Unset):
            wake_wait = self.wake_wait.to_dict()

        guest_execution: dict[str, Any] | Unset = UNSET
        if not isinstance(self.guest_execution, Unset):
            guest_execution = self.guest_execution.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "path": path,
                "requests": requests,
                "over_budget": over_budget,
                "p95_ms": p95_ms,
                "observed_wakes": observed_wakes,
            }
        )
        if p95_wake_wait_ms is not UNSET:
            field_dict["p95_wake_wait_ms"] = p95_wake_wait_ms
        if example_wake_id is not UNSET:
            field_dict["example_wake_id"] = example_wake_id
        if wake_wait is not UNSET:
            field_dict["wake_wait"] = wake_wait
        if guest_execution is not UNSET:
            field_dict["guest_execution"] = guest_execution

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.request_execution_timing import RequestExecutionTiming

        d = dict(src_dict)
        path = check_request_execution_cohort_path(d.pop("path"))

        requests = d.pop("requests")

        over_budget = d.pop("over_budget")

        p95_ms = d.pop("p95_ms")

        observed_wakes = d.pop("observed_wakes")

        p95_wake_wait_ms = d.pop("p95_wake_wait_ms", UNSET)

        _example_wake_id = d.pop("example_wake_id", UNSET)
        example_wake_id: UUID | Unset
        if isinstance(_example_wake_id, Unset):
            example_wake_id = UNSET
        else:
            example_wake_id = UUID(_example_wake_id)

        _wake_wait = d.pop("wake_wait", UNSET)
        wake_wait: RequestExecutionTiming | Unset
        if isinstance(_wake_wait, Unset):
            wake_wait = UNSET
        else:
            wake_wait = RequestExecutionTiming.from_dict(_wake_wait)

        _guest_execution = d.pop("guest_execution", UNSET)
        guest_execution: RequestExecutionTiming | Unset
        if isinstance(_guest_execution, Unset):
            guest_execution = UNSET
        else:
            guest_execution = RequestExecutionTiming.from_dict(_guest_execution)

        request_execution_cohort = cls(
            path=path,
            requests=requests,
            over_budget=over_budget,
            p95_ms=p95_ms,
            observed_wakes=observed_wakes,
            p95_wake_wait_ms=p95_wake_wait_ms,
            example_wake_id=example_wake_id,
            wake_wait=wake_wait,
            guest_execution=guest_execution,
        )

        request_execution_cohort.additional_properties = d
        return request_execution_cohort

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
