from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="FlagExperimentIssuesSpend")


@_attrs_define
class FlagExperimentIssuesSpend:
    """Issue events of the variant's customers after first exposure, from the environment's deployments."""

    customers_with_issues: int
    events: int
    issue_days: int
    """Each issue counted once per customer and UTC day."""
    events_per_customer: float
    change_vs_control: float | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        customers_with_issues = self.customers_with_issues

        events = self.events

        issue_days = self.issue_days

        events_per_customer = self.events_per_customer

        change_vs_control = self.change_vs_control

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "customers_with_issues": customers_with_issues,
                "events": events,
                "issue_days": issue_days,
                "events_per_customer": events_per_customer,
            }
        )
        if change_vs_control is not UNSET:
            field_dict["change_vs_control"] = change_vs_control

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        customers_with_issues = d.pop("customers_with_issues")

        events = d.pop("events")

        issue_days = d.pop("issue_days")

        events_per_customer = d.pop("events_per_customer")

        change_vs_control = d.pop("change_vs_control", UNSET)

        flag_experiment_issues_spend = cls(
            customers_with_issues=customers_with_issues,
            events=events,
            issue_days=issue_days,
            events_per_customer=events_per_customer,
            change_vs_control=change_vs_control,
        )

        flag_experiment_issues_spend.additional_properties = d
        return flag_experiment_issues_spend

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
