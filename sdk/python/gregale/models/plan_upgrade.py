from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.plan_upgrade_currency import PlanUpgradeCurrency, check_plan_upgrade_currency
from ..models.plan_upgrade_plan import PlanUpgradePlan, check_plan_upgrade_plan
from ..types import UNSET, Unset

T = TypeVar("T", bound="PlanUpgrade")


@_attrs_define
class PlanUpgrade:
    """The lowest Gregale plan that lifts a plan-limit refusal, and its price. Omitted when no plan lifts it."""

    plan: PlanUpgradePlan
    """The plan to move to."""
    monthly_price_cents: int
    """The plan's monthly list price in cents, before tax."""
    currency: PlanUpgradeCurrency
    """The currency of the price."""
    organization: str | Unset = UNSET
    """The slug of the organization whose plan refused the request. Omitted for your personal account's plan."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        plan: str = self.plan

        monthly_price_cents = self.monthly_price_cents

        currency: str = self.currency

        organization = self.organization

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "plan": plan,
                "monthly_price_cents": monthly_price_cents,
                "currency": currency,
            }
        )
        if organization is not UNSET:
            field_dict["organization"] = organization

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        plan = check_plan_upgrade_plan(d.pop("plan"))

        monthly_price_cents = d.pop("monthly_price_cents")

        currency = check_plan_upgrade_currency(d.pop("currency"))

        organization = d.pop("organization", UNSET)

        plan_upgrade = cls(
            plan=plan,
            monthly_price_cents=monthly_price_cents,
            currency=currency,
            organization=organization,
        )

        plan_upgrade.additional_properties = d
        return plan_upgrade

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
