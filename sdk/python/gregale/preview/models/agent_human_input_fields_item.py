from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.agent_human_input_fields_item_type import (
    AgentHumanInputFieldsItemType,
    check_agent_human_input_fields_item_type,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="AgentHumanInputFieldsItem")


@_attrs_define
class AgentHumanInputFieldsItem:
    name: str
    label: str
    type_: AgentHumanInputFieldsItemType
    required: bool | Unset = UNSET
    choices: list[str] | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        name = self.name

        label = self.label

        type_: str = self.type_

        required = self.required

        choices: list[str] | Unset = UNSET
        if not isinstance(self.choices, Unset):
            choices = self.choices

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "name": name,
                "label": label,
                "type": type_,
            }
        )
        if required is not UNSET:
            field_dict["required"] = required
        if choices is not UNSET:
            field_dict["choices"] = choices

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        name = d.pop("name")

        label = d.pop("label")

        type_ = check_agent_human_input_fields_item_type(d.pop("type"))

        required = d.pop("required", UNSET)

        choices = cast(list[str], d.pop("choices", UNSET))

        agent_human_input_fields_item = cls(
            name=name,
            label=label,
            type_=type_,
            required=required,
            choices=choices,
        )

        agent_human_input_fields_item.additional_properties = d
        return agent_human_input_fields_item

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
