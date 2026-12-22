from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="AgentLimitValue")


@_attrs_define
class AgentLimitValue:
    """One of an agent connection's limits."""

    value: int
    """The limit in force."""
    default: int
    """The plan's default."""
    max_: int
    """The most a person may set on this plan."""
    own: int | Unset = UNSET
    """The connection's own setting; absent when it uses the default."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        value = self.value

        default = self.default

        max_ = self.max_

        own = self.own

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "value": value,
                "default": default,
                "max": max_,
            }
        )
        if own is not UNSET:
            field_dict["own"] = own

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        value = d.pop("value")

        default = d.pop("default")

        max_ = d.pop("max")

        own = d.pop("own", UNSET)

        agent_limit_value = cls(
            value=value,
            default=default,
            max_=max_,
            own=own,
        )

        agent_limit_value.additional_properties = d
        return agent_limit_value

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
