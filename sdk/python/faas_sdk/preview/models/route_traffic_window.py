from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="RouteTrafficWindow")


@_attrs_define
class RouteTrafficWindow:
    """Half-open comparison window with independent coverage. The request count, error rate and p95 are omitted if the full
    window is unavailable.

    """

    from_: datetime.datetime
    until: datetime.datetime
    telemetry_complete: bool | Unset = UNSET
    telemetry_gaps: list[str] | Unset = UNSET
    requests: int | Unset = UNSET
    error_rate_pct: float | Unset = UNSET
    p95_ms: int | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        from_ = self.from_.isoformat()

        until = self.until.isoformat()

        telemetry_complete = self.telemetry_complete

        telemetry_gaps: list[str] | Unset = UNSET
        if not isinstance(self.telemetry_gaps, Unset):
            telemetry_gaps = self.telemetry_gaps

        requests = self.requests

        error_rate_pct = self.error_rate_pct

        p95_ms = self.p95_ms

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "from": from_,
                "until": until,
            }
        )
        if telemetry_complete is not UNSET:
            field_dict["telemetry_complete"] = telemetry_complete
        if telemetry_gaps is not UNSET:
            field_dict["telemetry_gaps"] = telemetry_gaps
        if requests is not UNSET:
            field_dict["requests"] = requests
        if error_rate_pct is not UNSET:
            field_dict["error_rate_pct"] = error_rate_pct
        if p95_ms is not UNSET:
            field_dict["p95_ms"] = p95_ms

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        from_ = datetime.datetime.fromisoformat(d.pop("from"))

        until = datetime.datetime.fromisoformat(d.pop("until"))

        telemetry_complete = d.pop("telemetry_complete", UNSET)

        telemetry_gaps = cast(list[str], d.pop("telemetry_gaps", UNSET))

        requests = d.pop("requests", UNSET)

        error_rate_pct = d.pop("error_rate_pct", UNSET)

        p95_ms = d.pop("p95_ms", UNSET)

        route_traffic_window = cls(
            from_=from_,
            until=until,
            telemetry_complete=telemetry_complete,
            telemetry_gaps=telemetry_gaps,
            requests=requests,
            error_rate_pct=error_rate_pct,
            p95_ms=p95_ms,
        )

        route_traffic_window.additional_properties = d
        return route_traffic_window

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
