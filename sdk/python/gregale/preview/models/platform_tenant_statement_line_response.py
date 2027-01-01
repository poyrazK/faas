from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="PlatformTenantStatementLineResponse")


@_attrs_define
class PlatformTenantStatementLineResponse:
    """Compact immutable invoice line grouped by app, tenant-attributed consumer, surface, or JWT rule, and effective price
    source. window_start is the earliest included UTC minute; window_end is the exclusive end after the latest included
    minute and may span gaps. Exact minute coverage remains internal for additive revisions. Exactly one of consumer_id,
    surface_id, or jwt_authorization_rule_id is present. Each line is billable_units × price_millicents_per_unit; free
    allowance units and each ladder step have their own line. In an adjustment that re-prices a month for a tenant
    allowance or tiers, a line is the difference from finalized revisions and can be negative, while the revision total
    never is. An AI line instead carries ai_integration_id; its billable_units are AI gateway tokens and its amount is
    their provider cost with the tenant card's markup, at price 0. A line of hosted agent runs carries agent_id and
    agent_offer_revision instead; its billable_units are runs at the offer's price, or usage-priced runs at price 0
    whose amount is their total.

    """

    window_start: datetime.datetime
    window_end: datetime.datetime
    """Exclusive end after the latest included UTC minute; gaps inside the interval may have no usage."""
    billable_units: int
    """Units on this line; negative only in a re-priced month adjustment."""
    amount_millicents: int
    """billable_units × price_millicents_per_unit; negative only in a re-priced month adjustment."""
    app_id: UUID | Unset = UNSET
    """Absent on an agent run line, and on an AI line for a caller outside Gregale."""
    consumer_id: UUID | Unset = UNSET
    surface_id: UUID | Unset = UNSET
    jwt_authorization_rule_id: UUID | Unset = UNSET
    ai_integration_id: UUID | Unset = UNSET
    """The AI gateway integration of an AI line; never beside consumer_id, surface_id or jwt_authorization_rule_id."""
    agent_id: UUID | Unset = UNSET
    """The hosted agent of an agent run line, which has no app, consumer, surface or rate card."""
    agent_offer_revision: int | Unset = UNSET
    """The revision of the agent's offer that priced the runs; present with agent_id."""
    rate_card_id: UUID | Unset = UNSET
    platform_tenant_rate_card_id: UUID | Unset = UNSET
    """Tenant-wide price source; mutually exclusive with rate_card_id."""
    currency: str | Unset = UNSET
    price_millicents_per_unit: int | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        window_start = self.window_start.isoformat()

        window_end = self.window_end.isoformat()

        billable_units = self.billable_units

        amount_millicents = self.amount_millicents

        app_id: str | Unset = UNSET
        if not isinstance(self.app_id, Unset):
            app_id = str(self.app_id)

        consumer_id: str | Unset = UNSET
        if not isinstance(self.consumer_id, Unset):
            consumer_id = str(self.consumer_id)

        surface_id: str | Unset = UNSET
        if not isinstance(self.surface_id, Unset):
            surface_id = str(self.surface_id)

        jwt_authorization_rule_id: str | Unset = UNSET
        if not isinstance(self.jwt_authorization_rule_id, Unset):
            jwt_authorization_rule_id = str(self.jwt_authorization_rule_id)

        ai_integration_id: str | Unset = UNSET
        if not isinstance(self.ai_integration_id, Unset):
            ai_integration_id = str(self.ai_integration_id)

        agent_id: str | Unset = UNSET
        if not isinstance(self.agent_id, Unset):
            agent_id = str(self.agent_id)

        agent_offer_revision = self.agent_offer_revision

        rate_card_id: str | Unset = UNSET
        if not isinstance(self.rate_card_id, Unset):
            rate_card_id = str(self.rate_card_id)

        platform_tenant_rate_card_id: str | Unset = UNSET
        if not isinstance(self.platform_tenant_rate_card_id, Unset):
            platform_tenant_rate_card_id = str(self.platform_tenant_rate_card_id)

        currency = self.currency

        price_millicents_per_unit = self.price_millicents_per_unit

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "window_start": window_start,
                "window_end": window_end,
                "billable_units": billable_units,
                "amount_millicents": amount_millicents,
            }
        )
        if app_id is not UNSET:
            field_dict["app_id"] = app_id
        if consumer_id is not UNSET:
            field_dict["consumer_id"] = consumer_id
        if surface_id is not UNSET:
            field_dict["surface_id"] = surface_id
        if jwt_authorization_rule_id is not UNSET:
            field_dict["jwt_authorization_rule_id"] = jwt_authorization_rule_id
        if ai_integration_id is not UNSET:
            field_dict["ai_integration_id"] = ai_integration_id
        if agent_id is not UNSET:
            field_dict["agent_id"] = agent_id
        if agent_offer_revision is not UNSET:
            field_dict["agent_offer_revision"] = agent_offer_revision
        if rate_card_id is not UNSET:
            field_dict["rate_card_id"] = rate_card_id
        if platform_tenant_rate_card_id is not UNSET:
            field_dict["platform_tenant_rate_card_id"] = platform_tenant_rate_card_id
        if currency is not UNSET:
            field_dict["currency"] = currency
        if price_millicents_per_unit is not UNSET:
            field_dict["price_millicents_per_unit"] = price_millicents_per_unit

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        window_start = datetime.datetime.fromisoformat(d.pop("window_start"))

        window_end = datetime.datetime.fromisoformat(d.pop("window_end"))

        billable_units = d.pop("billable_units")

        amount_millicents = d.pop("amount_millicents")

        _app_id = d.pop("app_id", UNSET)
        app_id: UUID | Unset
        if isinstance(_app_id, Unset):
            app_id = UNSET
        else:
            app_id = UUID(_app_id)

        _consumer_id = d.pop("consumer_id", UNSET)
        consumer_id: UUID | Unset
        if isinstance(_consumer_id, Unset):
            consumer_id = UNSET
        else:
            consumer_id = UUID(_consumer_id)

        _surface_id = d.pop("surface_id", UNSET)
        surface_id: UUID | Unset
        if isinstance(_surface_id, Unset):
            surface_id = UNSET
        else:
            surface_id = UUID(_surface_id)

        _jwt_authorization_rule_id = d.pop("jwt_authorization_rule_id", UNSET)
        jwt_authorization_rule_id: UUID | Unset
        if isinstance(_jwt_authorization_rule_id, Unset):
            jwt_authorization_rule_id = UNSET
        else:
            jwt_authorization_rule_id = UUID(_jwt_authorization_rule_id)

        _ai_integration_id = d.pop("ai_integration_id", UNSET)
        ai_integration_id: UUID | Unset
        if isinstance(_ai_integration_id, Unset):
            ai_integration_id = UNSET
        else:
            ai_integration_id = UUID(_ai_integration_id)

        _agent_id = d.pop("agent_id", UNSET)
        agent_id: UUID | Unset
        if isinstance(_agent_id, Unset):
            agent_id = UNSET
        else:
            agent_id = UUID(_agent_id)

        agent_offer_revision = d.pop("agent_offer_revision", UNSET)

        _rate_card_id = d.pop("rate_card_id", UNSET)
        rate_card_id: UUID | Unset
        if isinstance(_rate_card_id, Unset):
            rate_card_id = UNSET
        else:
            rate_card_id = UUID(_rate_card_id)

        _platform_tenant_rate_card_id = d.pop("platform_tenant_rate_card_id", UNSET)
        platform_tenant_rate_card_id: UUID | Unset
        if isinstance(_platform_tenant_rate_card_id, Unset):
            platform_tenant_rate_card_id = UNSET
        else:
            platform_tenant_rate_card_id = UUID(_platform_tenant_rate_card_id)

        currency = d.pop("currency", UNSET)

        price_millicents_per_unit = d.pop("price_millicents_per_unit", UNSET)

        platform_tenant_statement_line_response = cls(
            window_start=window_start,
            window_end=window_end,
            billable_units=billable_units,
            amount_millicents=amount_millicents,
            app_id=app_id,
            consumer_id=consumer_id,
            surface_id=surface_id,
            jwt_authorization_rule_id=jwt_authorization_rule_id,
            ai_integration_id=ai_integration_id,
            agent_id=agent_id,
            agent_offer_revision=agent_offer_revision,
            rate_card_id=rate_card_id,
            platform_tenant_rate_card_id=platform_tenant_rate_card_id,
            currency=currency,
            price_millicents_per_unit=price_millicents_per_unit,
        )

        platform_tenant_statement_line_response.additional_properties = d
        return platform_tenant_statement_line_response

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
