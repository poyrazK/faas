from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.hosted_agent_scoring_criterion import HostedAgentScoringCriterion


T = TypeVar("T", bound="HostedAgentScoring")


@_attrs_define
class HostedAgentScoring:
    """The model that grades a version's runs, its criteria and its monthly budget."""

    model: str
    criteria: list[HostedAgentScoringCriterion]
    monthly_budget_millicents: int
    provider: str | Unset = UNSET
    sample: int | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        model = self.model

        criteria = []
        for criteria_item_data in self.criteria:
            criteria_item = criteria_item_data.to_dict()
            criteria.append(criteria_item)

        monthly_budget_millicents = self.monthly_budget_millicents

        provider = self.provider

        sample = self.sample

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "model": model,
                "criteria": criteria,
                "monthly_budget_millicents": monthly_budget_millicents,
            }
        )
        if provider is not UNSET:
            field_dict["provider"] = provider
        if sample is not UNSET:
            field_dict["sample"] = sample

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.hosted_agent_scoring_criterion import HostedAgentScoringCriterion

        d = dict(src_dict)
        model = d.pop("model")

        criteria = []
        _criteria = d.pop("criteria")
        for criteria_item_data in _criteria:
            criteria_item = HostedAgentScoringCriterion.from_dict(criteria_item_data)

            criteria.append(criteria_item)

        monthly_budget_millicents = d.pop("monthly_budget_millicents")

        provider = d.pop("provider", UNSET)

        sample = d.pop("sample", UNSET)

        hosted_agent_scoring = cls(
            model=model,
            criteria=criteria,
            monthly_budget_millicents=monthly_budget_millicents,
            provider=provider,
            sample=sample,
        )

        hosted_agent_scoring.additional_properties = d
        return hosted_agent_scoring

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
