from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define

from ..models.agent_plan_mandate_request_max_plan import (
    AgentPlanMandateRequestMaxPlan,
    check_agent_plan_mandate_request_max_plan,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="AgentPlanMandateRequest")


@_attrs_define
class AgentPlanMandateRequest:
    """Lets an agent connection upgrade the plan without asking, up to max_plan."""

    max_plan: AgentPlanMandateRequestMaxPlan
    """The highest plan the agent may move the account to."""
    expires_in_days: int | Unset = 90
    """Days until the mandate ends."""

    def to_dict(self) -> dict[str, Any]:
        max_plan: str = self.max_plan

        expires_in_days = self.expires_in_days

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "max_plan": max_plan,
            }
        )
        if expires_in_days is not UNSET:
            field_dict["expires_in_days"] = expires_in_days

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        max_plan = check_agent_plan_mandate_request_max_plan(d.pop("max_plan"))

        expires_in_days = d.pop("expires_in_days", UNSET)

        agent_plan_mandate_request = cls(
            max_plan=max_plan,
            expires_in_days=expires_in_days,
        )

        return agent_plan_mandate_request
