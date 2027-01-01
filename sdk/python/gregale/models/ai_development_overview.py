from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.ai_development_call import AIDevelopmentCall
    from ..models.ai_development_token import AIDevelopmentToken


T = TypeVar("T", bound="AIDevelopmentOverview")


@_attrs_define
class AIDevelopmentOverview:
    """An app's development credentials, their usage and recent calls."""

    tokens: list[AIDevelopmentToken]
    calls: list[AIDevelopmentCall]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        tokens = []
        for tokens_item_data in self.tokens:
            tokens_item = tokens_item_data.to_dict()
            tokens.append(tokens_item)

        calls = []
        for calls_item_data in self.calls:
            calls_item = calls_item_data.to_dict()
            calls.append(calls_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "tokens": tokens,
                "calls": calls,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.ai_development_call import AIDevelopmentCall
        from ..models.ai_development_token import AIDevelopmentToken

        d = dict(src_dict)
        tokens = []
        _tokens = d.pop("tokens")
        for tokens_item_data in _tokens:
            tokens_item = AIDevelopmentToken.from_dict(tokens_item_data)

            tokens.append(tokens_item)

        calls = []
        _calls = d.pop("calls")
        for calls_item_data in _calls:
            calls_item = AIDevelopmentCall.from_dict(calls_item_data)

            calls.append(calls_item)

        ai_development_overview = cls(
            tokens=tokens,
            calls=calls,
        )

        ai_development_overview.additional_properties = d
        return ai_development_overview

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
