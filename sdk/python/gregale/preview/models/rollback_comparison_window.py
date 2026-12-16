from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.rollback_comparison_metrics import RollbackComparisonMetrics


T = TypeVar("T", bound="RollbackComparisonWindow")


@_attrs_define
class RollbackComparisonWindow:
    """One settled minute shared by both deployments."""

    start: datetime.datetime
    end: datetime.datetime
    target: RollbackComparisonMetrics
    """ Request and latency metrics for one deployment in the window. """
    predecessor: RollbackComparisonMetrics
    """ Request and latency metrics for one deployment in the window. """
    error_status: str
    """ Observed when both sides have enough requests to compare 5xx rates. """
    latency_status: str
    """ Observed when both sides have enough eligible latency samples to compare p95. """
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        start = self.start.isoformat()

        end = self.end.isoformat()

        target = self.target.to_dict()

        predecessor = self.predecessor.to_dict()

        error_status = self.error_status

        latency_status = self.latency_status

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "start": start,
                "end": end,
                "target": target,
                "predecessor": predecessor,
                "error_status": error_status,
                "latency_status": latency_status,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.rollback_comparison_metrics import RollbackComparisonMetrics

        d = dict(src_dict)
        start = datetime.datetime.fromisoformat(d.pop("start"))

        end = datetime.datetime.fromisoformat(d.pop("end"))

        target = RollbackComparisonMetrics.from_dict(d.pop("target"))

        predecessor = RollbackComparisonMetrics.from_dict(d.pop("predecessor"))

        error_status = d.pop("error_status")

        latency_status = d.pop("latency_status")

        rollback_comparison_window = cls(
            start=start,
            end=end,
            target=target,
            predecessor=predecessor,
            error_status=error_status,
            latency_status=latency_status,
        )

        rollback_comparison_window.additional_properties = d
        return rollback_comparison_window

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
