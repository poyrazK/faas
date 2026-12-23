from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.platform_tenant_plan_request_tier_mode import (
    PlatformTenantPlanRequestTierMode,
    check_platform_tenant_plan_request_tier_mode,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.api_consumer_rate_card_tier import APIConsumerRateCardTier
    from ..models.platform_tenant_plan_budget import PlatformTenantPlanBudget
    from ..models.platform_tenant_plan_request_route_weights import PlatformTenantPlanRequestRouteWeights


T = TypeVar("T", bound="PlatformTenantPlanRequest")


@_attrs_define
class PlatformTenantPlanRequest:
    """A reusable tenant plan: rate card terms and an optional request budget that assigning the plan applies."""

    name: str
    currency: str
    price_millicents_per_unit: int
    included_units_per_month: int | Unset = UNSET
    tiers: list[APIConsumerRateCardTier] | Unset = UNSET
    route_weights: PlatformTenantPlanRequestRouteWeights | Unset = UNSET
    request_budget: PlatformTenantPlanBudget | Unset = UNSET
    """The request budget a tenant plan sets; zero disables a ceiling."""
    unit: str | Unset = "request"
    """What the card a plan assignment creates prices. Assigning a plan also starts a free card for each other unit
    the tenant is charged for, so the plan is the tenant's whole price."""
    base_fee_millicents_per_month: int | Unset = UNSET
    """Fixed monthly charge per tenant the plan's card sets."""
    minimum_millicents_per_month: int | Unset = UNSET
    """Minimum monthly usage charge per tenant the plan's card sets."""
    prorate_monthly_fees: bool | Unset = False
    """Prorate the first month's fees."""
    tier_mode: PlatformTenantPlanRequestTierMode | Unset = "graduated"
    """How the plan's ladder prices a tenant's month; volume needs tiers."""
    ai_customer_daily_token_limit: int | None | Unset = UNSET
    """AI tokens each customer on the plan may use per UTC day in every AI integration of the account. Applies at
    once to customers on the plan; a customer's own limit on an integration wins. On update, null clears it and a
    missing key keeps it."""
    ai_customer_daily_cost_limit_millicents: int | None | Unset = UNSET
    """AI cost in USD millicents each customer on the plan may use per UTC day in every AI integration of the
    account. Same rules as ai_customer_daily_token_limit."""
    ai_markup_basis_points: int | None | Unset = UNSET
    """AI gateway markup the rate card an assignment creates bills (USD request plans only). On update, null clears
    it and a missing key keeps it."""
    self_serve_rank: int | None | Unset = UNSET
    """Offers the plan to tenants, who may pick it themselves; a higher rank is a bigger plan. Unique per account.
    A plan with a monthly fee or minimum needs prorate_monthly_fees. On update, null clears it and a missing key
    keeps it."""
    features: list[str] | None | Unset = UNSET
    """Feature keys the plan includes. Null does not restrict features; an empty list includes none. Applies at
    once to customers on the plan. On update, null clears the list and a missing key keeps it."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        name = self.name

        currency = self.currency

        price_millicents_per_unit = self.price_millicents_per_unit

        included_units_per_month = self.included_units_per_month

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

        ai_customer_daily_token_limit: int | None | Unset
        if isinstance(self.ai_customer_daily_token_limit, Unset):
            ai_customer_daily_token_limit = UNSET
        else:
            ai_customer_daily_token_limit = self.ai_customer_daily_token_limit

        ai_customer_daily_cost_limit_millicents: int | None | Unset
        if isinstance(self.ai_customer_daily_cost_limit_millicents, Unset):
            ai_customer_daily_cost_limit_millicents = UNSET
        else:
            ai_customer_daily_cost_limit_millicents = self.ai_customer_daily_cost_limit_millicents

        ai_markup_basis_points: int | None | Unset
        if isinstance(self.ai_markup_basis_points, Unset):
            ai_markup_basis_points = UNSET
        else:
            ai_markup_basis_points = self.ai_markup_basis_points

        self_serve_rank: int | None | Unset
        if isinstance(self.self_serve_rank, Unset):
            self_serve_rank = UNSET
        else:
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
                "name": name,
                "currency": currency,
                "price_millicents_per_unit": price_millicents_per_unit,
            }
        )
        if included_units_per_month is not UNSET:
            field_dict["included_units_per_month"] = included_units_per_month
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
        from ..models.platform_tenant_plan_request_route_weights import PlatformTenantPlanRequestRouteWeights

        d = dict(src_dict)
        name = d.pop("name")

        currency = d.pop("currency")

        price_millicents_per_unit = d.pop("price_millicents_per_unit")

        included_units_per_month = d.pop("included_units_per_month", UNSET)

        _tiers = d.pop("tiers", UNSET)
        tiers: list[APIConsumerRateCardTier] | Unset = UNSET
        if _tiers is not UNSET:
            tiers = []
            for tiers_item_data in _tiers:
                tiers_item = APIConsumerRateCardTier.from_dict(tiers_item_data)

                tiers.append(tiers_item)

        _route_weights = d.pop("route_weights", UNSET)
        route_weights: PlatformTenantPlanRequestRouteWeights | Unset
        if isinstance(_route_weights, Unset):
            route_weights = UNSET
        else:
            route_weights = PlatformTenantPlanRequestRouteWeights.from_dict(_route_weights)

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
        tier_mode: PlatformTenantPlanRequestTierMode | Unset
        if isinstance(_tier_mode, Unset):
            tier_mode = UNSET
        else:
            tier_mode = check_platform_tenant_plan_request_tier_mode(_tier_mode)

        def _parse_ai_customer_daily_token_limit(data: object) -> int | None | Unset:
            if data is None:
                return data
            if isinstance(data, Unset):
                return data
            return cast(int | None | Unset, data)

        ai_customer_daily_token_limit = _parse_ai_customer_daily_token_limit(
            d.pop("ai_customer_daily_token_limit", UNSET)
        )

        def _parse_ai_customer_daily_cost_limit_millicents(data: object) -> int | None | Unset:
            if data is None:
                return data
            if isinstance(data, Unset):
                return data
            return cast(int | None | Unset, data)

        ai_customer_daily_cost_limit_millicents = _parse_ai_customer_daily_cost_limit_millicents(
            d.pop("ai_customer_daily_cost_limit_millicents", UNSET)
        )

        def _parse_ai_markup_basis_points(data: object) -> int | None | Unset:
            if data is None:
                return data
            if isinstance(data, Unset):
                return data
            return cast(int | None | Unset, data)

        ai_markup_basis_points = _parse_ai_markup_basis_points(d.pop("ai_markup_basis_points", UNSET))

        def _parse_self_serve_rank(data: object) -> int | None | Unset:
            if data is None:
                return data
            if isinstance(data, Unset):
                return data
            return cast(int | None | Unset, data)

        self_serve_rank = _parse_self_serve_rank(d.pop("self_serve_rank", UNSET))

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

        platform_tenant_plan_request = cls(
            name=name,
            currency=currency,
            price_millicents_per_unit=price_millicents_per_unit,
            included_units_per_month=included_units_per_month,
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

        platform_tenant_plan_request.additional_properties = d
        return platform_tenant_plan_request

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
