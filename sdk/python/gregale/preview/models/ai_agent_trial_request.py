from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.ai_agent_trial_request_suite import AIAgentTrialRequestSuite
    from ..models.ai_task_rollout_config import AITaskRolloutConfig


T = TypeVar("T", bound="AIAgentTrialRequest")


@_attrs_define
class AIAgentTrialRequest:
    """Request to prepare an agent trial against the app's task routes."""

    config: AITaskRolloutConfig
    """Arms, split and stop rules of a task rollout."""
    suite: AIAgentTrialRequestSuite
    repeats: int
    max_seconds: int
    budget_millicents: int
    id: UUID | Unset = UNSET
    quote: str | Unset = UNSET
    issued_at: int | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        config = self.config.to_dict()

        suite = self.suite.to_dict()

        repeats = self.repeats

        max_seconds = self.max_seconds

        budget_millicents = self.budget_millicents

        id: str | Unset = UNSET
        if not isinstance(self.id, Unset):
            id = str(self.id)

        quote = self.quote

        issued_at = self.issued_at

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "config": config,
                "suite": suite,
                "repeats": repeats,
                "max_seconds": max_seconds,
                "budget_millicents": budget_millicents,
            }
        )
        if id is not UNSET:
            field_dict["id"] = id
        if quote is not UNSET:
            field_dict["quote"] = quote
        if issued_at is not UNSET:
            field_dict["issued_at"] = issued_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.ai_agent_trial_request_suite import AIAgentTrialRequestSuite
        from ..models.ai_task_rollout_config import AITaskRolloutConfig

        d = dict(src_dict)
        config = AITaskRolloutConfig.from_dict(d.pop("config"))

        suite = AIAgentTrialRequestSuite.from_dict(d.pop("suite"))

        repeats = d.pop("repeats")

        max_seconds = d.pop("max_seconds")

        budget_millicents = d.pop("budget_millicents")

        _id = d.pop("id", UNSET)
        id: UUID | Unset
        if isinstance(_id, Unset):
            id = UNSET
        else:
            id = UUID(_id)

        quote = d.pop("quote", UNSET)

        issued_at = d.pop("issued_at", UNSET)

        ai_agent_trial_request = cls(
            config=config,
            suite=suite,
            repeats=repeats,
            max_seconds=max_seconds,
            budget_millicents=budget_millicents,
            id=id,
            quote=quote,
            issued_at=issued_at,
        )

        ai_agent_trial_request.additional_properties = d
        return ai_agent_trial_request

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
