from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.financial_cost_breakdown_by import FinancialCostBreakdownBy, check_financial_cost_breakdown_by

if TYPE_CHECKING:
    from ..models.financial_cost_group import FinancialCostGroup


T = TypeVar("T", bound="FinancialCostBreakdown")


@_attrs_define
class FinancialCostBreakdown:
    """The report's allocations summed by the requested grouping; present only when the request named `by`. The groups add
    up to the meters' allocated totals.

    """

    by: FinancialCostBreakdownBy
    groups: list[FinancialCostGroup]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        by: str = self.by

        groups = []
        for groups_item_data in self.groups:
            groups_item = groups_item_data.to_dict()
            groups.append(groups_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "by": by,
                "groups": groups,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.financial_cost_group import FinancialCostGroup

        d = dict(src_dict)
        by = check_financial_cost_breakdown_by(d.pop("by"))

        groups = []
        _groups = d.pop("groups")
        for groups_item_data in _groups:
            groups_item = FinancialCostGroup.from_dict(groups_item_data)

            groups.append(groups_item)

        financial_cost_breakdown = cls(
            by=by,
            groups=groups,
        )

        financial_cost_breakdown.additional_properties = d
        return financial_cost_breakdown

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
