from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.gregale_ai_model_kind import GregaleAIModelKind, check_gregale_ai_model_kind

T = TypeVar("T", bound="GregaleAIModel")


@_attrs_define
class GregaleAIModel:
    """An AI model Gregale supplies."""

    name: str
    kind: GregaleAIModelKind
    input_millicents_per_mtok: int
    """Price per million input tokens in millicents (USD 0.00001)."""
    cached_input_millicents_per_mtok: int
    """Price per million cached input tokens."""
    output_millicents_per_mtok: int
    """Price per million output tokens."""
    context_tokens: int
    max_output_tokens: int
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        name = self.name

        kind: str = self.kind

        input_millicents_per_mtok = self.input_millicents_per_mtok

        cached_input_millicents_per_mtok = self.cached_input_millicents_per_mtok

        output_millicents_per_mtok = self.output_millicents_per_mtok

        context_tokens = self.context_tokens

        max_output_tokens = self.max_output_tokens

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "name": name,
                "kind": kind,
                "input_millicents_per_mtok": input_millicents_per_mtok,
                "cached_input_millicents_per_mtok": cached_input_millicents_per_mtok,
                "output_millicents_per_mtok": output_millicents_per_mtok,
                "context_tokens": context_tokens,
                "max_output_tokens": max_output_tokens,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        name = d.pop("name")

        kind = check_gregale_ai_model_kind(d.pop("kind"))

        input_millicents_per_mtok = d.pop("input_millicents_per_mtok")

        cached_input_millicents_per_mtok = d.pop("cached_input_millicents_per_mtok")

        output_millicents_per_mtok = d.pop("output_millicents_per_mtok")

        context_tokens = d.pop("context_tokens")

        max_output_tokens = d.pop("max_output_tokens")

        gregale_ai_model = cls(
            name=name,
            kind=kind,
            input_millicents_per_mtok=input_millicents_per_mtok,
            cached_input_millicents_per_mtok=cached_input_millicents_per_mtok,
            output_millicents_per_mtok=output_millicents_per_mtok,
            context_tokens=context_tokens,
            max_output_tokens=max_output_tokens,
        )

        gregale_ai_model.additional_properties = d
        return gregale_ai_model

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
