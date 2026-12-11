from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.financial_cost_group_kind import FinancialCostGroupKind, check_financial_cost_group_kind
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.financial_cost_group_meter import FinancialCostGroupMeter


T = TypeVar("T", bound="FinancialCostGroup")


@_attrs_define
class FinancialCostGroup:
    """One project, member or other bucket, largest net cost first. `id` is the project or account ID and is absent for a
    bucket that names no row.

    """

    name: str
    kind: FinancialCostGroupKind
    net_millicents: int
    meters: list[FinancialCostGroupMeter]
    id: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        name = self.name

        kind: str = self.kind

        net_millicents = self.net_millicents

        meters = []
        for meters_item_data in self.meters:
            meters_item = meters_item_data.to_dict()
            meters.append(meters_item)

        id = self.id

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "name": name,
                "kind": kind,
                "net_millicents": net_millicents,
                "meters": meters,
            }
        )
        if id is not UNSET:
            field_dict["id"] = id

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.financial_cost_group_meter import FinancialCostGroupMeter

        d = dict(src_dict)
        name = d.pop("name")

        kind = check_financial_cost_group_kind(d.pop("kind"))

        net_millicents = d.pop("net_millicents")

        meters = []
        _meters = d.pop("meters")
        for meters_item_data in _meters:
            meters_item = FinancialCostGroupMeter.from_dict(meters_item_data)

            meters.append(meters_item)

        id = d.pop("id", UNSET)

        financial_cost_group = cls(
            name=name,
            kind=kind,
            net_millicents=net_millicents,
            meters=meters,
            id=id,
        )

        financial_cost_group.additional_properties = d
        return financial_cost_group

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
