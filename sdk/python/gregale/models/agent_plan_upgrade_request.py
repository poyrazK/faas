from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define

from ..models.agent_plan_upgrade_request_plan import AgentPlanUpgradeRequestPlan, check_agent_plan_upgrade_request_plan

T = TypeVar("T", bound="AgentPlanUpgradeRequest")


@_attrs_define
class AgentPlanUpgradeRequest:
    """The plan an agent moves its account to."""

    plan: AgentPlanUpgradeRequestPlan
    """A plan above the account's current one."""

    def to_dict(self) -> dict[str, Any]:
        plan: str = self.plan

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "plan": plan,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        plan = check_agent_plan_upgrade_request_plan(d.pop("plan"))

        agent_plan_upgrade_request = cls(
            plan=plan,
        )

        return agent_plan_upgrade_request
