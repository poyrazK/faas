from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="AIComparisonTarget")


@_attrs_define
class AIComparisonTarget:
    """Provider and model one side of a comparison runs on."""

    integration_id: UUID
    provider: str
    model: str
    estimate_millicents: int
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        integration_id = str(self.integration_id)

        provider = self.provider

        model = self.model

        estimate_millicents = self.estimate_millicents

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "integration_id": integration_id,
                "provider": provider,
                "model": model,
                "estimate_millicents": estimate_millicents,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        integration_id = UUID(d.pop("integration_id"))

        provider = d.pop("provider")

        model = d.pop("model")

        estimate_millicents = d.pop("estimate_millicents")

        ai_comparison_target = cls(
            integration_id=integration_id,
            provider=provider,
            model=model,
            estimate_millicents=estimate_millicents,
        )

        ai_comparison_target.additional_properties = d
        return ai_comparison_target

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
