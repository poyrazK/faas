from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.route_release_verdict_signal_metric import (
    RouteReleaseVerdictSignalMetric,
    check_route_release_verdict_signal_metric,
)
from ..models.route_release_verdict_signal_status import (
    RouteReleaseVerdictSignalStatus,
    check_route_release_verdict_signal_status,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="RouteReleaseVerdictSignal")


@_attrs_define
class RouteReleaseVerdictSignal:
    """For server errors the threshold and measured rates are percentages and the delta is in percentage points. Latency
    values are milliseconds.

    """

    metric: RouteReleaseVerdictSignalMetric
    status: RouteReleaseVerdictSignalStatus
    reason: str
    threshold: float
    minimum_requests: int
    baseline: float | Unset = UNSET
    candidate: float | Unset = UNSET
    delta: float | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        metric: str = self.metric

        status: str = self.status

        reason = self.reason

        threshold = self.threshold

        minimum_requests = self.minimum_requests

        baseline = self.baseline

        candidate = self.candidate

        delta = self.delta

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "metric": metric,
                "status": status,
                "reason": reason,
                "threshold": threshold,
                "minimum_requests": minimum_requests,
            }
        )
        if baseline is not UNSET:
            field_dict["baseline"] = baseline
        if candidate is not UNSET:
            field_dict["candidate"] = candidate
        if delta is not UNSET:
            field_dict["delta"] = delta

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        metric = check_route_release_verdict_signal_metric(d.pop("metric"))

        status = check_route_release_verdict_signal_status(d.pop("status"))

        reason = d.pop("reason")

        threshold = d.pop("threshold")

        minimum_requests = d.pop("minimum_requests")

        baseline = d.pop("baseline", UNSET)

        candidate = d.pop("candidate", UNSET)

        delta = d.pop("delta", UNSET)

        route_release_verdict_signal = cls(
            metric=metric,
            status=status,
            reason=reason,
            threshold=threshold,
            minimum_requests=minimum_requests,
            baseline=baseline,
            candidate=candidate,
            delta=delta,
        )

        route_release_verdict_signal.additional_properties = d
        return route_release_verdict_signal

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
