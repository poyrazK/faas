from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.route_release_verdict import RouteReleaseVerdict


T = TypeVar("T", bound="RouteReleaseReviewRow")


@_attrs_define
class RouteReleaseReviewRow:
    """A budgeted route verdict with measured changes when the shared request samples are sufficient."""

    method: str
    path: str
    verdict: RouteReleaseVerdict
    """Advisory assessment using the current configured route budget and complete observed minutes shared by both
    releases."""
    error_rate_delta_pp: float | Unset = UNSET
    """Candidate minus baseline 5xx rate in percentage points when both samples are large enough."""
    p95_delta_ms: float | Unset = UNSET
    """Candidate minus baseline p95 latency in milliseconds when both samples are large enough."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        method = self.method

        path = self.path

        verdict = self.verdict.to_dict()

        error_rate_delta_pp = self.error_rate_delta_pp

        p95_delta_ms = self.p95_delta_ms

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "method": method,
                "path": path,
                "verdict": verdict,
            }
        )
        if error_rate_delta_pp is not UNSET:
            field_dict["error_rate_delta_pp"] = error_rate_delta_pp
        if p95_delta_ms is not UNSET:
            field_dict["p95_delta_ms"] = p95_delta_ms

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.route_release_verdict import RouteReleaseVerdict

        d = dict(src_dict)
        method = d.pop("method")

        path = d.pop("path")

        verdict = RouteReleaseVerdict.from_dict(d.pop("verdict"))

        error_rate_delta_pp = d.pop("error_rate_delta_pp", UNSET)

        p95_delta_ms = d.pop("p95_delta_ms", UNSET)

        route_release_review_row = cls(
            method=method,
            path=path,
            verdict=verdict,
            error_rate_delta_pp=error_rate_delta_pp,
            p95_delta_ms=p95_delta_ms,
        )

        route_release_review_row.additional_properties = d
        return route_release_review_row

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
