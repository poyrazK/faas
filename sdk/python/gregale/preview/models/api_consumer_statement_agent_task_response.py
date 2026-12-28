from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="APIConsumerStatementAgentTaskResponse")


@_attrs_define
class APIConsumerStatementAgentTaskResponse:
    """One completed paid handoff from another account's agent, charged at the skill's card price."""

    handoff_id: UUID
    skill: str
    charged_at: datetime.datetime
    amount_millicents: int
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        handoff_id = str(self.handoff_id)

        skill = self.skill

        charged_at = self.charged_at.isoformat()

        amount_millicents = self.amount_millicents

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "handoff_id": handoff_id,
                "skill": skill,
                "charged_at": charged_at,
                "amount_millicents": amount_millicents,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        handoff_id = UUID(d.pop("handoff_id"))

        skill = d.pop("skill")

        charged_at = datetime.datetime.fromisoformat(d.pop("charged_at"))

        amount_millicents = d.pop("amount_millicents")

        api_consumer_statement_agent_task_response = cls(
            handoff_id=handoff_id,
            skill=skill,
            charged_at=charged_at,
            amount_millicents=amount_millicents,
        )

        api_consumer_statement_agent_task_response.additional_properties = d
        return api_consumer_statement_agent_task_response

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
