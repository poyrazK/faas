from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.ai_task_recommendation_action import AITaskRecommendationAction, check_ai_task_recommendation_action

T = TypeVar("T", bound="AITaskRecommendation")


@_attrs_define
class AITaskRecommendation:
    """Recommended next step for a study or rollout, with reasons."""

    action: AITaskRecommendationAction
    reasons: list[str]
    estimated_savings_millicents_per_completion: int | None
    lower_95_millicents: int | None
    upper_95_millicents: int | None
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        action: str = self.action

        reasons = self.reasons

        estimated_savings_millicents_per_completion: int | None
        estimated_savings_millicents_per_completion = self.estimated_savings_millicents_per_completion

        lower_95_millicents: int | None
        lower_95_millicents = self.lower_95_millicents

        upper_95_millicents: int | None
        upper_95_millicents = self.upper_95_millicents

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "action": action,
                "reasons": reasons,
                "estimated_savings_millicents_per_completion": estimated_savings_millicents_per_completion,
                "lower_95_millicents": lower_95_millicents,
                "upper_95_millicents": upper_95_millicents,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        action = check_ai_task_recommendation_action(d.pop("action"))

        reasons = cast(list[str], d.pop("reasons"))

        def _parse_estimated_savings_millicents_per_completion(data: object) -> int | None:
            if data is None:
                return data
            return cast(int | None, data)

        estimated_savings_millicents_per_completion = _parse_estimated_savings_millicents_per_completion(
            d.pop("estimated_savings_millicents_per_completion")
        )

        def _parse_lower_95_millicents(data: object) -> int | None:
            if data is None:
                return data
            return cast(int | None, data)

        lower_95_millicents = _parse_lower_95_millicents(d.pop("lower_95_millicents"))

        def _parse_upper_95_millicents(data: object) -> int | None:
            if data is None:
                return data
            return cast(int | None, data)

        upper_95_millicents = _parse_upper_95_millicents(d.pop("upper_95_millicents"))

        ai_task_recommendation = cls(
            action=action,
            reasons=reasons,
            estimated_savings_millicents_per_completion=estimated_savings_millicents_per_completion,
            lower_95_millicents=lower_95_millicents,
            upper_95_millicents=upper_95_millicents,
        )

        ai_task_recommendation.additional_properties = d
        return ai_task_recommendation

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
