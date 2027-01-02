from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.financial_budget_meter_amount_meter import (
    FinancialBudgetMeterAmountMeter,
    check_financial_budget_meter_amount_meter,
)

T = TypeVar("T", bound="FinancialBudgetMeterAmount")


@_attrs_define
class FinancialBudgetMeterAmount:
    """One meter's part of a budget's known spending."""

    meter: FinancialBudgetMeterAmountMeter
    known_millicents: int
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        meter: str = self.meter

        known_millicents = self.known_millicents

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "meter": meter,
                "known_millicents": known_millicents,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        meter = check_financial_budget_meter_amount_meter(d.pop("meter"))

        known_millicents = d.pop("known_millicents")

        financial_budget_meter_amount = cls(
            meter=meter,
            known_millicents=known_millicents,
        )

        financial_budget_meter_amount.additional_properties = d
        return financial_budget_meter_amount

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
