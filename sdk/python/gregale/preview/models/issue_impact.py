from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="IssueImpact")


@_attrs_define
class IssueImpact:
    """Observed retained customer impact within an explicit time window; unknown identity remains unattributed."""

    window_start: datetime.datetime
    window_end: datetime.datetime
    identified_customers: int
    observed_events: int
    unattributed_events: int
    coverage: str
    identified_users: int | Unset = UNSET
    """Distinct end users of verified customers in this window (window_start to window_end), by JWT sub digest,
    from audited requests and exact trace samples; a lower bound (ADR-20261209093623)."""
    unknown_http_batches: int | Unset = UNSET
    """Legacy HTTP batches in this impact window have unknown folded weights; observed events are a lower bound."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        window_start = self.window_start.isoformat()

        window_end = self.window_end.isoformat()

        identified_customers = self.identified_customers

        observed_events = self.observed_events

        unattributed_events = self.unattributed_events

        coverage = self.coverage

        identified_users = self.identified_users

        unknown_http_batches = self.unknown_http_batches

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "window_start": window_start,
                "window_end": window_end,
                "identified_customers": identified_customers,
                "observed_events": observed_events,
                "unattributed_events": unattributed_events,
                "coverage": coverage,
            }
        )
        if identified_users is not UNSET:
            field_dict["identified_users"] = identified_users
        if unknown_http_batches is not UNSET:
            field_dict["unknown_http_batches"] = unknown_http_batches

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        window_start = datetime.datetime.fromisoformat(d.pop("window_start"))

        window_end = datetime.datetime.fromisoformat(d.pop("window_end"))

        identified_customers = d.pop("identified_customers")

        observed_events = d.pop("observed_events")

        unattributed_events = d.pop("unattributed_events")

        coverage = d.pop("coverage")

        identified_users = d.pop("identified_users", UNSET)

        unknown_http_batches = d.pop("unknown_http_batches", UNSET)

        issue_impact = cls(
            window_start=window_start,
            window_end=window_end,
            identified_customers=identified_customers,
            observed_events=observed_events,
            unattributed_events=unattributed_events,
            coverage=coverage,
            identified_users=identified_users,
            unknown_http_batches=unknown_http_batches,
        )

        issue_impact.additional_properties = d
        return issue_impact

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
