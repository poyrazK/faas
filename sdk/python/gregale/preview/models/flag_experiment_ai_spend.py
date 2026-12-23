from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="FlagExperimentAISpend")


@_attrs_define
class FlagExperimentAISpend:
    """AI gateway use by the variant's customers after first exposure, from the project's apps; cost in USD millicents."""

    customers_with_ai: int
    requests: int
    tokens: int
    cost_millicents: int
    mean_cost_millicents: int
    """Cost per exposed customer"""
    change_vs_control: float | Unset = UNSET
    """Relative change of the mean against control (0.42 = 42% more); absent on control and while control's mean is
    0."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        customers_with_ai = self.customers_with_ai

        requests = self.requests

        tokens = self.tokens

        cost_millicents = self.cost_millicents

        mean_cost_millicents = self.mean_cost_millicents

        change_vs_control = self.change_vs_control

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "customers_with_ai": customers_with_ai,
                "requests": requests,
                "tokens": tokens,
                "cost_millicents": cost_millicents,
                "mean_cost_millicents": mean_cost_millicents,
            }
        )
        if change_vs_control is not UNSET:
            field_dict["change_vs_control"] = change_vs_control

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        customers_with_ai = d.pop("customers_with_ai")

        requests = d.pop("requests")

        tokens = d.pop("tokens")

        cost_millicents = d.pop("cost_millicents")

        mean_cost_millicents = d.pop("mean_cost_millicents")

        change_vs_control = d.pop("change_vs_control", UNSET)

        flag_experiment_ai_spend = cls(
            customers_with_ai=customers_with_ai,
            requests=requests,
            tokens=tokens,
            cost_millicents=cost_millicents,
            mean_cost_millicents=mean_cost_millicents,
            change_vs_control=change_vs_control,
        )

        flag_experiment_ai_spend.additional_properties = d
        return flag_experiment_ai_spend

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
