from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.agent_plan_mandate_response_max_plan import (
    AgentPlanMandateResponseMaxPlan,
    check_agent_plan_mandate_response_max_plan,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="AgentPlanMandateResponse")


@_attrs_define
class AgentPlanMandateResponse:
    """The plan an agent connection may upgrade the account to without asking."""

    active: bool
    """False when the agent has no mandate or it expired: every upgrade asks a person."""
    max_plan: AgentPlanMandateResponseMaxPlan | Unset = UNSET
    """The mandate's ceiling; absent when it is not active."""
    max_monthly_price_cents: int | Unset = UNSET
    """That plan's monthly list price in cents, before tax."""
    expires_at: datetime.datetime | Unset = UNSET
    """When the mandate ends."""
    created_at: datetime.datetime | Unset = UNSET
    """When a person last set it."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        active = self.active

        max_plan: str | Unset = UNSET
        if not isinstance(self.max_plan, Unset):
            max_plan = self.max_plan

        max_monthly_price_cents = self.max_monthly_price_cents

        expires_at: str | Unset = UNSET
        if not isinstance(self.expires_at, Unset):
            expires_at = self.expires_at.isoformat()

        created_at: str | Unset = UNSET
        if not isinstance(self.created_at, Unset):
            created_at = self.created_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "active": active,
            }
        )
        if max_plan is not UNSET:
            field_dict["max_plan"] = max_plan
        if max_monthly_price_cents is not UNSET:
            field_dict["max_monthly_price_cents"] = max_monthly_price_cents
        if expires_at is not UNSET:
            field_dict["expires_at"] = expires_at
        if created_at is not UNSET:
            field_dict["created_at"] = created_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        active = d.pop("active")

        _max_plan = d.pop("max_plan", UNSET)
        max_plan: AgentPlanMandateResponseMaxPlan | Unset
        if isinstance(_max_plan, Unset):
            max_plan = UNSET
        else:
            max_plan = check_agent_plan_mandate_response_max_plan(_max_plan)

        max_monthly_price_cents = d.pop("max_monthly_price_cents", UNSET)

        _expires_at = d.pop("expires_at", UNSET)
        expires_at: datetime.datetime | Unset
        if isinstance(_expires_at, Unset):
            expires_at = UNSET
        else:
            expires_at = datetime.datetime.fromisoformat(_expires_at)

        _created_at = d.pop("created_at", UNSET)
        created_at: datetime.datetime | Unset
        if isinstance(_created_at, Unset):
            created_at = UNSET
        else:
            created_at = datetime.datetime.fromisoformat(_created_at)

        agent_plan_mandate_response = cls(
            active=active,
            max_plan=max_plan,
            max_monthly_price_cents=max_monthly_price_cents,
            expires_at=expires_at,
            created_at=created_at,
        )

        agent_plan_mandate_response.additional_properties = d
        return agent_plan_mandate_response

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
