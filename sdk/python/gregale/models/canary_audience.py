from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="CanaryAudience")


@_attrs_define
class CanaryAudience:
    """The customers a customer stage serves. A verified customer who matches any list is included."""

    customers: list[str] | Unset = UNSET
    """Platform customer IDs. A deploy request may also use `ref:EXTERNAL_REF`; the stored audience holds the ID."""
    plans: list[str] | Unset = UNSET
    """Names of the account's customer plans."""
    cohorts: list[str] | Unset = UNSET
    """Cohort keys of the project's production environment."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        customers: list[str] | Unset = UNSET
        if not isinstance(self.customers, Unset):
            customers = self.customers

        plans: list[str] | Unset = UNSET
        if not isinstance(self.plans, Unset):
            plans = self.plans

        cohorts: list[str] | Unset = UNSET
        if not isinstance(self.cohorts, Unset):
            cohorts = self.cohorts

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update({})
        if customers is not UNSET:
            field_dict["customers"] = customers
        if plans is not UNSET:
            field_dict["plans"] = plans
        if cohorts is not UNSET:
            field_dict["cohorts"] = cohorts

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        customers = cast(list[str], d.pop("customers", UNSET))

        plans = cast(list[str], d.pop("plans", UNSET))

        cohorts = cast(list[str], d.pop("cohorts", UNSET))

        canary_audience = cls(
            customers=customers,
            plans=plans,
            cohorts=cohorts,
        )

        canary_audience.additional_properties = d
        return canary_audience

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
