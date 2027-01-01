from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="AIModelAllowances")


@_attrs_define
class AIModelAllowances:
    """The monthly allowance each paid plan includes, in millicents."""

    hobby_millicents: int
    pro_millicents: int
    scale_millicents: int
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        hobby_millicents = self.hobby_millicents

        pro_millicents = self.pro_millicents

        scale_millicents = self.scale_millicents

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "hobby_millicents": hobby_millicents,
                "pro_millicents": pro_millicents,
                "scale_millicents": scale_millicents,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        hobby_millicents = d.pop("hobby_millicents")

        pro_millicents = d.pop("pro_millicents")

        scale_millicents = d.pop("scale_millicents")

        ai_model_allowances = cls(
            hobby_millicents=hobby_millicents,
            pro_millicents=pro_millicents,
            scale_millicents=scale_millicents,
        )

        ai_model_allowances.additional_properties = d
        return ai_model_allowances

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
