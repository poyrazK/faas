from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="AIAgentTrialTarget")


@_attrs_define
class AIAgentTrialTarget:
    """Model target one arm of an agent trial runs against."""

    integration_id: UUID
    model: str
    price_sha256: str
    per_call_millicents: int
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        integration_id = str(self.integration_id)

        model = self.model

        price_sha256 = self.price_sha256

        per_call_millicents = self.per_call_millicents

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "integration_id": integration_id,
                "model": model,
                "price_sha256": price_sha256,
                "per_call_millicents": per_call_millicents,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        integration_id = UUID(d.pop("integration_id"))

        model = d.pop("model")

        price_sha256 = d.pop("price_sha256")

        per_call_millicents = d.pop("per_call_millicents")

        ai_agent_trial_target = cls(
            integration_id=integration_id,
            model=model,
            price_sha256=price_sha256,
            per_call_millicents=per_call_millicents,
        )

        ai_agent_trial_target.additional_properties = d
        return ai_agent_trial_target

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
