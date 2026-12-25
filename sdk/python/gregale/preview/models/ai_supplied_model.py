from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.ai_supplied_model_kind import AISuppliedModelKind, check_ai_supplied_model_kind
from ..models.ai_supplied_model_output_limit_field import (
    AISuppliedModelOutputLimitField,
    check_ai_supplied_model_output_limit_field,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="AISuppliedModel")


@_attrs_define
class AISuppliedModel:
    """A supplied model as operators configure it."""

    name: str
    supplier: str
    supplier_model: str
    """The name the supplier uses."""
    kind: AISuppliedModelKind
    output_limit_field: AISuppliedModelOutputLimitField
    input_millicents_per_mtok: int
    """Customer price of a million input tokens in millicents (USD 0.00001)."""
    cached_input_millicents_per_mtok: int
    """Customer price of a million cached input tokens in millicents."""
    output_millicents_per_mtok: int
    """Customer price of a million output tokens in millicents."""
    context_tokens: int
    max_output_tokens: int
    enabled: bool
    updated_at: datetime.datetime | Unset = UNSET
    """Set by the server."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        name = self.name

        supplier = self.supplier

        supplier_model = self.supplier_model

        kind: str = self.kind

        output_limit_field: str = self.output_limit_field

        input_millicents_per_mtok = self.input_millicents_per_mtok

        cached_input_millicents_per_mtok = self.cached_input_millicents_per_mtok

        output_millicents_per_mtok = self.output_millicents_per_mtok

        context_tokens = self.context_tokens

        max_output_tokens = self.max_output_tokens

        enabled = self.enabled

        updated_at: str | Unset = UNSET
        if not isinstance(self.updated_at, Unset):
            updated_at = self.updated_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "name": name,
                "supplier": supplier,
                "supplier_model": supplier_model,
                "kind": kind,
                "output_limit_field": output_limit_field,
                "input_millicents_per_mtok": input_millicents_per_mtok,
                "cached_input_millicents_per_mtok": cached_input_millicents_per_mtok,
                "output_millicents_per_mtok": output_millicents_per_mtok,
                "context_tokens": context_tokens,
                "max_output_tokens": max_output_tokens,
                "enabled": enabled,
            }
        )
        if updated_at is not UNSET:
            field_dict["updated_at"] = updated_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        name = d.pop("name")

        supplier = d.pop("supplier")

        supplier_model = d.pop("supplier_model")

        kind = check_ai_supplied_model_kind(d.pop("kind"))

        output_limit_field = check_ai_supplied_model_output_limit_field(d.pop("output_limit_field"))

        input_millicents_per_mtok = d.pop("input_millicents_per_mtok")

        cached_input_millicents_per_mtok = d.pop("cached_input_millicents_per_mtok")

        output_millicents_per_mtok = d.pop("output_millicents_per_mtok")

        context_tokens = d.pop("context_tokens")

        max_output_tokens = d.pop("max_output_tokens")

        enabled = d.pop("enabled")

        _updated_at = d.pop("updated_at", UNSET)
        updated_at: datetime.datetime | Unset
        if isinstance(_updated_at, Unset):
            updated_at = UNSET
        else:
            updated_at = datetime.datetime.fromisoformat(_updated_at)

        ai_supplied_model = cls(
            name=name,
            supplier=supplier,
            supplier_model=supplier_model,
            kind=kind,
            output_limit_field=output_limit_field,
            input_millicents_per_mtok=input_millicents_per_mtok,
            cached_input_millicents_per_mtok=cached_input_millicents_per_mtok,
            output_millicents_per_mtok=output_millicents_per_mtok,
            context_tokens=context_tokens,
            max_output_tokens=max_output_tokens,
            enabled=enabled,
            updated_at=updated_at,
        )

        ai_supplied_model.additional_properties = d
        return ai_supplied_model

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
