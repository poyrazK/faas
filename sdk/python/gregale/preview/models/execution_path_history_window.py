from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.execution_path_history_cohort import ExecutionPathHistoryCohort
    from ..models.execution_path_history_stats import ExecutionPathHistoryStats


T = TypeVar("T", bound="ExecutionPathHistoryWindow")


@_attrs_define
class ExecutionPathHistoryWindow:
    """Execution path breakdown for one time window."""

    from_: datetime.datetime
    until: datetime.datetime
    total: ExecutionPathHistoryStats
    """Request counts and latency for one execution path over a window."""
    paths: list[ExecutionPathHistoryCohort]
    path_requests: int
    """Requests with execution-path evidence, including explicit unknown classifications."""
    path_coverage_complete: bool
    """Path request counts reconcile with the route total in every hour of the window."""
    telemetry_complete: bool | Unset = UNSET
    """Platform telemetry completeness for a comparison window, when known."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        from_ = self.from_.isoformat()

        until = self.until.isoformat()

        total = self.total.to_dict()

        paths = []
        for paths_item_data in self.paths:
            paths_item = paths_item_data.to_dict()
            paths.append(paths_item)

        path_requests = self.path_requests

        path_coverage_complete = self.path_coverage_complete

        telemetry_complete = self.telemetry_complete

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "from": from_,
                "until": until,
                "total": total,
                "paths": paths,
                "path_requests": path_requests,
                "path_coverage_complete": path_coverage_complete,
            }
        )
        if telemetry_complete is not UNSET:
            field_dict["telemetry_complete"] = telemetry_complete

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.execution_path_history_cohort import ExecutionPathHistoryCohort
        from ..models.execution_path_history_stats import ExecutionPathHistoryStats

        d = dict(src_dict)
        from_ = datetime.datetime.fromisoformat(d.pop("from"))

        until = datetime.datetime.fromisoformat(d.pop("until"))

        total = ExecutionPathHistoryStats.from_dict(d.pop("total"))

        paths = []
        _paths = d.pop("paths")
        for paths_item_data in _paths:
            paths_item = ExecutionPathHistoryCohort.from_dict(paths_item_data)

            paths.append(paths_item)

        path_requests = d.pop("path_requests")

        path_coverage_complete = d.pop("path_coverage_complete")

        telemetry_complete = d.pop("telemetry_complete", UNSET)

        execution_path_history_window = cls(
            from_=from_,
            until=until,
            total=total,
            paths=paths,
            path_requests=path_requests,
            path_coverage_complete=path_coverage_complete,
            telemetry_complete=telemetry_complete,
        )

        execution_path_history_window.additional_properties = d
        return execution_path_history_window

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
