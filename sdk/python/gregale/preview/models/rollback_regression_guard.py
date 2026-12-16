from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="RollbackRegressionGuard")


@_attrs_define
class RollbackRegressionGuard:
    """Relative comparison decision for an acknowledged partial rollback split."""

    status: str
    """ One of checking, passed or failed. """
    reason: str | Unset = UNSET
    method: str | Unset = UNSET
    path: str | Unset = UNSET
    metric: str | Unset = UNSET
    """ The affected signal, either 5xx or p95, when available. """
    route_generation: int | Unset = UNSET
    """ The routing generation whose gateways acknowledged the split. """
    observe_after: datetime.datetime | Unset = UNSET
    """ The gateway acknowledgement time that anchors both comparison windows. """
    window_start: datetime.datetime | Unset = UNSET
    """ Inclusive start of the extended comparison windows, when used. """
    window_end: datetime.datetime | Unset = UNSET
    """ Exclusive end of the extended comparison windows, when used. """
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status = self.status

        reason = self.reason

        method = self.method

        path = self.path

        metric = self.metric

        route_generation = self.route_generation

        observe_after: str | Unset = UNSET
        if not isinstance(self.observe_after, Unset):
            observe_after = self.observe_after.isoformat()

        window_start: str | Unset = UNSET
        if not isinstance(self.window_start, Unset):
            window_start = self.window_start.isoformat()

        window_end: str | Unset = UNSET
        if not isinstance(self.window_end, Unset):
            window_end = self.window_end.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
            }
        )
        if reason is not UNSET:
            field_dict["reason"] = reason
        if method is not UNSET:
            field_dict["method"] = method
        if path is not UNSET:
            field_dict["path"] = path
        if metric is not UNSET:
            field_dict["metric"] = metric
        if route_generation is not UNSET:
            field_dict["route_generation"] = route_generation
        if observe_after is not UNSET:
            field_dict["observe_after"] = observe_after
        if window_start is not UNSET:
            field_dict["window_start"] = window_start
        if window_end is not UNSET:
            field_dict["window_end"] = window_end

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        status = d.pop("status")

        reason = d.pop("reason", UNSET)

        method = d.pop("method", UNSET)

        path = d.pop("path", UNSET)

        metric = d.pop("metric", UNSET)

        route_generation = d.pop("route_generation", UNSET)

        _observe_after = d.pop("observe_after", UNSET)
        observe_after: datetime.datetime | Unset
        if isinstance(_observe_after, Unset):
            observe_after = UNSET
        else:
            observe_after = datetime.datetime.fromisoformat(_observe_after)

        _window_start = d.pop("window_start", UNSET)
        window_start: datetime.datetime | Unset
        if isinstance(_window_start, Unset):
            window_start = UNSET
        else:
            window_start = datetime.datetime.fromisoformat(_window_start)

        _window_end = d.pop("window_end", UNSET)
        window_end: datetime.datetime | Unset
        if isinstance(_window_end, Unset):
            window_end = UNSET
        else:
            window_end = datetime.datetime.fromisoformat(_window_end)

        rollback_regression_guard = cls(
            status=status,
            reason=reason,
            method=method,
            path=path,
            metric=metric,
            route_generation=route_generation,
            observe_after=observe_after,
            window_start=window_start,
            window_end=window_end,
        )

        rollback_regression_guard.additional_properties = d
        return rollback_regression_guard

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
