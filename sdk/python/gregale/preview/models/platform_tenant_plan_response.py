from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.platform_tenant_plan_response_tier_mode import (
    PlatformTenantPlanResponseTierMode,
    check_platform_tenant_plan_response_tier_mode,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.api_consumer_rate_card_tier import APIConsumerRateCardTier
    from ..models.platform_tenant_plan_budget import PlatformTenantPlanBudget
    from ..models.platform_tenant_plan_response_route_weights import PlatformTenantPlanResponseRouteWeights


T = TypeVar("T", bound="PlatformTenantPlanResponse")


@_attrs_define
class PlatformTenantPlanResponse:
    """One tenant plan."""

    id: UUID
    name: str
    currency: str
    price_millicents_per_unit: int
    included_units_per_month: int
    created_at: datetime.datetime
    updated_at: datetime.datetime
    tiers: list[APIConsumerRateCardTier] | Unset = UNSET
    route_weights: PlatformTenantPlanResponseRouteWeights | Unset = UNSET
    request_budget: PlatformTenantPlanBudget | Unset = UNSET
    """The request budget a tenant plan sets; zero disables a ceiling."""
    unit: str | Unset = UNSET
    """What the plan's card prices."""
    base_fee_millicents_per_month: int | Unset = UNSET
    minimum_millicents_per_month: int | Unset = UNSET
    prorate_monthly_fees: bool | Unset = UNSET
    tier_mode: PlatformTenantPlanResponseTierMode | Unset = UNSET
    """How the plan's ladder prices a month."""
    ai_customer_daily_token_limit: int | Unset = UNSET
    """AI tokens per customer per UTC day in every AI integration; absent when unset."""
    ai_customer_daily_cost_limit_millicents: int | Unset = UNSET
    """AI cost in USD millicents per customer per UTC day in every AI integration; absent when unset."""
    ai_markup_basis_points: int | Unset = UNSET
    """AI markup an assignment copies into the rate card; absent when unset."""
    self_serve_rank: int | Unset = UNSET
    """Rank among the plans tenants may pick themselves; absent when the plan is not offered."""
    features: list[str] | None | Unset = UNSET
    """Feature keys the plan includes; null when it does not restrict features."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        name = self.name

        currency = self.currency

        price_millicents_per_unit = self.price_millicents_per_unit

        included_units_per_month = self.included_units_per_month

        created_at = self.created_at.isoformat()

        updated_at = self.updated_at.isoformat()

        tiers: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.tiers, Unset):
            tiers = []
            for tiers_item_data in self.tiers:
                tiers_item = tiers_item_data.to_dict()
                tiers.append(tiers_item)

        route_weights: dict[str, Any] | Unset = UNSET
        if not isinstance(self.route_weights, Unset):
            route_weights = self.route_weights.to_dict()

        request_budget: dict[str, Any] | Unset = UNSET
        if not isinstance(self.request_budget, Unset):
            request_budget = self.request_budget.to_dict()

        unit = self.unit

        base_fee_millicents_per_month = self.base_fee_millicents_per_month

        minimum_millicents_per_month = self.minimum_millicents_per_month

        prorate_monthly_fees = self.prorate_monthly_fees

        tier_mode: str | Unset = UNSET
        if not isinstance(self.tier_mode, Unset):
            tier_mode = self.tier_mode

        ai_customer_daily_token_limit = self.ai_customer_daily_token_limit

        ai_customer_daily_cost_limit_millicents = self.ai_customer_daily_cost_limit_millicents

        ai_markup_basis_points = self.ai_markup_basis_points

        self_serve_rank = self.self_serve_rank

        features: list[str] | None | Unset
        if isinstance(self.features, Unset):
            features = UNSET
        elif isinstance(self.features, list):
            features = self.features

        else:
            features = self.features

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "name": name,
                "currency": currency,
                "price_millicents_per_unit": price_millicents_per_unit,
                "included_units_per_month": included_units_per_month,
                "created_at": created_at,
                "updated_at": updated_at,
            }
        )
        if tiers is not UNSET:
            field_dict["tiers"] = tiers
        if route_weights is not UNSET:
            field_dict["route_weights"] = route_weights
        if request_budget is not UNSET:
            field_dict["request_budget"] = request_budget
        if unit is not UNSET:
            field_dict["unit"] = unit
        if base_fee_millicents_per_month is not UNSET:
            field_dict["base_fee_millicents_per_month"] = base_fee_millicents_per_month
        if minimum_millicents_per_month is not UNSET:
            field_dict["minimum_millicents_per_month"] = minimum_millicents_per_month
        if prorate_monthly_fees is not UNSET:
            field_dict["prorate_monthly_fees"] = prorate_monthly_fees
        if tier_mode is not UNSET:
            field_dict["tier_mode"] = tier_mode
        if ai_customer_daily_token_limit is not UNSET:
            field_dict["ai_customer_daily_token_limit"] = ai_customer_daily_token_limit
        if ai_customer_daily_cost_limit_millicents is not UNSET:
            field_dict["ai_customer_daily_cost_limit_millicents"] = ai_customer_daily_cost_limit_millicents
        if ai_markup_basis_points is not UNSET:
            field_dict["ai_markup_basis_points"] = ai_markup_basis_points
        if self_serve_rank is not UNSET:
            field_dict["self_serve_rank"] = self_serve_rank
        if features is not UNSET:
            field_dict["features"] = features

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.api_consumer_rate_card_tier import APIConsumerRateCardTier
        from ..models.platform_tenant_plan_budget import PlatformTenantPlanBudget
        from ..models.platform_tenant_plan_response_route_weights import PlatformTenantPlanResponseRouteWeights

        d = dict(src_dict)
        id = UUID(d.pop("id"))

        name = d.pop("name")

        currency = d.pop("currency")

        price_millicents_per_unit = d.pop("price_millicents_per_unit")

        included_units_per_month = d.pop("included_units_per_month")

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        updated_at = datetime.datetime.fromisoformat(d.pop("updated_at"))

        _tiers = d.pop("tiers", UNSET)
        tiers: list[APIConsumerRateCardTier] | Unset = UNSET
        if _tiers is not UNSET:
            tiers = []
            for tiers_item_data in _tiers:
                tiers_item = APIConsumerRateCardTier.from_dict(tiers_item_data)

                tiers.append(tiers_item)

        _route_weights = d.pop("route_weights", UNSET)
        route_weights: PlatformTenantPlanResponseRouteWeights | Unset
        if isinstance(_route_weights, Unset):
            route_weights = UNSET
        else:
            route_weights = PlatformTenantPlanResponseRouteWeights.from_dict(_route_weights)

        _request_budget = d.pop("request_budget", UNSET)
        request_budget: PlatformTenantPlanBudget | Unset
        if isinstance(_request_budget, Unset):
            request_budget = UNSET
        else:
            request_budget = PlatformTenantPlanBudget.from_dict(_request_budget)

        unit = d.pop("unit", UNSET)

        base_fee_millicents_per_month = d.pop("base_fee_millicents_per_month", UNSET)

        minimum_millicents_per_month = d.pop("minimum_millicents_per_month", UNSET)

        prorate_monthly_fees = d.pop("prorate_monthly_fees", UNSET)

        _tier_mode = d.pop("tier_mode", UNSET)
        tier_mode: PlatformTenantPlanResponseTierMode | Unset
        if isinstance(_tier_mode, Unset):
            tier_mode = UNSET
        else:
            tier_mode = check_platform_tenant_plan_response_tier_mode(_tier_mode)

        ai_customer_daily_token_limit = d.pop("ai_customer_daily_token_limit", UNSET)

        ai_customer_daily_cost_limit_millicents = d.pop("ai_customer_daily_cost_limit_millicents", UNSET)

        ai_markup_basis_points = d.pop("ai_markup_basis_points", UNSET)

        self_serve_rank = d.pop("self_serve_rank", UNSET)

        def _parse_features(data: object) -> list[str] | None | Unset:
            if data is None:
                return data
            if isinstance(data, Unset):
                return data
            try:
                if not isinstance(data, list):
                    raise TypeError()
                features_type_0 = cast(list[str], data)

                return features_type_0
            except (TypeError, ValueError, AttributeError, KeyError):
                pass
            return cast(list[str] | None | Unset, data)

        features = _parse_features(d.pop("features", UNSET))

        platform_tenant_plan_response = cls(
            id=id,
            name=name,
            currency=currency,
            price_millicents_per_unit=price_millicents_per_unit,
            included_units_per_month=included_units_per_month,
            created_at=created_at,
            updated_at=updated_at,
            tiers=tiers,
            route_weights=route_weights,
            request_budget=request_budget,
            unit=unit,
            base_fee_millicents_per_month=base_fee_millicents_per_month,
            minimum_millicents_per_month=minimum_millicents_per_month,
            prorate_monthly_fees=prorate_monthly_fees,
            tier_mode=tier_mode,
            ai_customer_daily_token_limit=ai_customer_daily_token_limit,
            ai_customer_daily_cost_limit_millicents=ai_customer_daily_cost_limit_millicents,
            ai_markup_basis_points=ai_markup_basis_points,
            self_serve_rank=self_serve_rank,
            features=features,
        )

        platform_tenant_plan_response.additional_properties = d
        return platform_tenant_plan_response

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
