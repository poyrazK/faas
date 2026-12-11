from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="RouteMonitorRegressionWindow")


@_attrs_define
class RouteMonitorRegressionWindow:
    """A whole settled 15-minute window with conservative bounds for the number of latency budget breaches."""

    from_: datetime.datetime
    until: datetime.datetime
    requests: int
    breach_min: int
    breach_max: int
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        from_ = self.from_.isoformat()

        until = self.until.isoformat()

        requests = self.requests

        breach_min = self.breach_min

        breach_max = self.breach_max

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "from": from_,
                "until": until,
                "requests": requests,
                "breach_min": breach_min,
                "breach_max": breach_max,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        from_ = datetime.datetime.fromisoformat(d.pop("from"))

        until = datetime.datetime.fromisoformat(d.pop("until"))

        requests = d.pop("requests")

        breach_min = d.pop("breach_min")

        breach_max = d.pop("breach_max")

        route_monitor_regression_window = cls(
            from_=from_,
            until=until,
            requests=requests,
            breach_min=breach_min,
            breach_max=breach_max,
        )

        route_monitor_regression_window.additional_properties = d
        return route_monitor_regression_window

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
