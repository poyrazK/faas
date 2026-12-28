from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="AITaskRolloutReviewTargetsItem")


@_attrs_define
class AITaskRolloutReviewTargetsItem:
    arm: str
    integration_id: UUID
    model: str
    position: int
    calls: int
    failures: int
    ai_spend_millicents: int
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        arm = self.arm

        integration_id = str(self.integration_id)

        model = self.model

        position = self.position

        calls = self.calls

        failures = self.failures

        ai_spend_millicents = self.ai_spend_millicents

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "arm": arm,
                "integration_id": integration_id,
                "model": model,
                "position": position,
                "calls": calls,
                "failures": failures,
                "ai_spend_millicents": ai_spend_millicents,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        arm = d.pop("arm")

        integration_id = UUID(d.pop("integration_id"))

        model = d.pop("model")

        position = d.pop("position")

        calls = d.pop("calls")

        failures = d.pop("failures")

        ai_spend_millicents = d.pop("ai_spend_millicents")

        ai_task_rollout_review_targets_item = cls(
            arm=arm,
            integration_id=integration_id,
            model=model,
            position=position,
            calls=calls,
            failures=failures,
            ai_spend_millicents=ai_spend_millicents,
        )

        ai_task_rollout_review_targets_item.additional_properties = d
        return ai_task_rollout_review_targets_item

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
