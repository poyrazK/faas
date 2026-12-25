from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="AIComparisonAnswer")


@_attrs_define
class AIComparisonAnswer:
    """One target's answer to a comparison case."""

    cost_millicents: int
    ttfb_ms: int | None
    error: bool
    text: str | Unset = UNSET
    valid: bool | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        cost_millicents = self.cost_millicents

        ttfb_ms: int | None
        ttfb_ms = self.ttfb_ms

        error = self.error

        text = self.text

        valid = self.valid

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "cost_millicents": cost_millicents,
                "ttfb_ms": ttfb_ms,
                "error": error,
            }
        )
        if text is not UNSET:
            field_dict["text"] = text
        if valid is not UNSET:
            field_dict["valid"] = valid

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        cost_millicents = d.pop("cost_millicents")

        def _parse_ttfb_ms(data: object) -> int | None:
            if data is None:
                return data
            return cast(int | None, data)

        ttfb_ms = _parse_ttfb_ms(d.pop("ttfb_ms"))

        error = d.pop("error")

        text = d.pop("text", UNSET)

        valid = d.pop("valid", UNSET)

        ai_comparison_answer = cls(
            cost_millicents=cost_millicents,
            ttfb_ms=ttfb_ms,
            error=error,
            text=text,
            valid=valid,
        )

        ai_comparison_answer.additional_properties = d
        return ai_comparison_answer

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
