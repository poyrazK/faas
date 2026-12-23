from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.platform_tenant_self_plan_tier_mode import (
    PlatformTenantSelfPlanTierMode,
    check_platform_tenant_self_plan_tier_mode,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.api_consumer_rate_card_tier import APIConsumerRateCardTier
    from ..models.platform_tenant_plan_budget import PlatformTenantPlanBudget
    from ..models.platform_tenant_self_plan_feature import PlatformTenantSelfPlanFeature


T = TypeVar("T", bound="PlatformTenantSelfPlan")


@_attrs_define
class PlatformTenantSelfPlan:
    """A plan as its tenant sees it."""

    id: UUID
    name: str
    currency: str
    unit: str
    price_millicents_per_unit: int
    included_units_per_month: int
    tier_mode: PlatformTenantSelfPlanTierMode
    self_serve_rank: int | Unset = UNSET
    """Higher is bigger; absent on a plan the owner did not offer."""
    tiers: list[APIConsumerRateCardTier] | Unset = UNSET
    base_fee_millicents_per_month: int | Unset = UNSET
    minimum_millicents_per_month: int | Unset = UNSET
    prorate_monthly_fees: bool | Unset = UNSET
    request_budget: PlatformTenantPlanBudget | Unset = UNSET
    """The request budget a tenant plan sets; zero disables a ceiling."""
    ai_customer_daily_token_limit: int | Unset = UNSET
    ai_customer_daily_cost_limit_millicents: int | Unset = UNSET
    features: list[PlatformTenantSelfPlanFeature] | None | Unset = UNSET
    """What the plan includes; null when it includes everything."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        name = self.name

        currency = self.currency

        unit = self.unit

        price_millicents_per_unit = self.price_millicents_per_unit

        included_units_per_month = self.included_units_per_month

        tier_mode: str = self.tier_mode

        self_serve_rank = self.self_serve_rank

        tiers: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.tiers, Unset):
            tiers = []
            for tiers_item_data in self.tiers:
                tiers_item = tiers_item_data.to_dict()
                tiers.append(tiers_item)

        base_fee_millicents_per_month = self.base_fee_millicents_per_month

        minimum_millicents_per_month = self.minimum_millicents_per_month

        prorate_monthly_fees = self.prorate_monthly_fees

        request_budget: dict[str, Any] | Unset = UNSET
        if not isinstance(self.request_budget, Unset):
            request_budget = self.request_budget.to_dict()

        ai_customer_daily_token_limit = self.ai_customer_daily_token_limit

        ai_customer_daily_cost_limit_millicents = self.ai_customer_daily_cost_limit_millicents

        features: list[dict[str, Any]] | None | Unset
        if isinstance(self.features, Unset):
            features = UNSET
        elif isinstance(self.features, list):
            features = []
            for features_type_0_item_data in self.features:
                features_type_0_item = features_type_0_item_data.to_dict()
                features.append(features_type_0_item)

        else:
            features = self.features

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "name": name,
                "currency": currency,
                "unit": unit,
                "price_millicents_per_unit": price_millicents_per_unit,
                "included_units_per_month": included_units_per_month,
                "tier_mode": tier_mode,
            }
        )
        if self_serve_rank is not UNSET:
            field_dict["self_serve_rank"] = self_serve_rank
        if tiers is not UNSET:
            field_dict["tiers"] = tiers
        if base_fee_millicents_per_month is not UNSET:
            field_dict["base_fee_millicents_per_month"] = base_fee_millicents_per_month
        if minimum_millicents_per_month is not UNSET:
            field_dict["minimum_millicents_per_month"] = minimum_millicents_per_month
        if prorate_monthly_fees is not UNSET:
            field_dict["prorate_monthly_fees"] = prorate_monthly_fees
        if request_budget is not UNSET:
            field_dict["request_budget"] = request_budget
        if ai_customer_daily_token_limit is not UNSET:
            field_dict["ai_customer_daily_token_limit"] = ai_customer_daily_token_limit
        if ai_customer_daily_cost_limit_millicents is not UNSET:
            field_dict["ai_customer_daily_cost_limit_millicents"] = ai_customer_daily_cost_limit_millicents
        if features is not UNSET:
            field_dict["features"] = features

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.api_consumer_rate_card_tier import APIConsumerRateCardTier
        from ..models.platform_tenant_plan_budget import PlatformTenantPlanBudget
        from ..models.platform_tenant_self_plan_feature import PlatformTenantSelfPlanFeature

        d = dict(src_dict)
        id = UUID(d.pop("id"))

        name = d.pop("name")

        currency = d.pop("currency")

        unit = d.pop("unit")

        price_millicents_per_unit = d.pop("price_millicents_per_unit")

        included_units_per_month = d.pop("included_units_per_month")

        tier_mode = check_platform_tenant_self_plan_tier_mode(d.pop("tier_mode"))

        self_serve_rank = d.pop("self_serve_rank", UNSET)

        _tiers = d.pop("tiers", UNSET)
        tiers: list[APIConsumerRateCardTier] | Unset = UNSET
        if _tiers is not UNSET:
            tiers = []
            for tiers_item_data in _tiers:
                tiers_item = APIConsumerRateCardTier.from_dict(tiers_item_data)

                tiers.append(tiers_item)

        base_fee_millicents_per_month = d.pop("base_fee_millicents_per_month", UNSET)

        minimum_millicents_per_month = d.pop("minimum_millicents_per_month", UNSET)

        prorate_monthly_fees = d.pop("prorate_monthly_fees", UNSET)

        _request_budget = d.pop("request_budget", UNSET)
        request_budget: PlatformTenantPlanBudget | Unset
        if isinstance(_request_budget, Unset):
            request_budget = UNSET
        else:
            request_budget = PlatformTenantPlanBudget.from_dict(_request_budget)

        ai_customer_daily_token_limit = d.pop("ai_customer_daily_token_limit", UNSET)

        ai_customer_daily_cost_limit_millicents = d.pop("ai_customer_daily_cost_limit_millicents", UNSET)

        def _parse_features(data: object) -> list[PlatformTenantSelfPlanFeature] | None | Unset:
            if data is None:
                return data
            if isinstance(data, Unset):
                return data
            try:
                if not isinstance(data, list):
                    raise TypeError()
                features_type_0 = []
                _features_type_0 = data
                for features_type_0_item_data in _features_type_0:
                    features_type_0_item = PlatformTenantSelfPlanFeature.from_dict(features_type_0_item_data)

                    features_type_0.append(features_type_0_item)

                return features_type_0
            except (TypeError, ValueError, AttributeError, KeyError):
                pass
            return cast(list[PlatformTenantSelfPlanFeature] | None | Unset, data)

        features = _parse_features(d.pop("features", UNSET))

        platform_tenant_self_plan = cls(
            id=id,
            name=name,
            currency=currency,
            unit=unit,
            price_millicents_per_unit=price_millicents_per_unit,
            included_units_per_month=included_units_per_month,
            tier_mode=tier_mode,
            self_serve_rank=self_serve_rank,
            tiers=tiers,
            base_fee_millicents_per_month=base_fee_millicents_per_month,
            minimum_millicents_per_month=minimum_millicents_per_month,
            prorate_monthly_fees=prorate_monthly_fees,
            request_budget=request_budget,
            ai_customer_daily_token_limit=ai_customer_daily_token_limit,
            ai_customer_daily_cost_limit_millicents=ai_customer_daily_cost_limit_millicents,
            features=features,
        )

        platform_tenant_self_plan.additional_properties = d
        return platform_tenant_self_plan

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
