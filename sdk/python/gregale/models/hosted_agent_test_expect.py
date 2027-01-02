from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="HostedAgentTestExpect")


@_attrs_define
class HostedAgentTestExpect:
    """One check of a run's result. Exactly one of equals, contains and exists is set."""

    pointer: str
    equals: Any | Unset = UNSET
    contains: str | Unset = UNSET
    exists: bool | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        pointer = self.pointer

        equals = self.equals

        contains = self.contains

        exists = self.exists

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "pointer": pointer,
            }
        )
        if equals is not UNSET:
            field_dict["equals"] = equals
        if contains is not UNSET:
            field_dict["contains"] = contains
        if exists is not UNSET:
            field_dict["exists"] = exists

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        pointer = d.pop("pointer")

        equals = d.pop("equals", UNSET)

        contains = d.pop("contains", UNSET)

        exists = d.pop("exists", UNSET)

        hosted_agent_test_expect = cls(
            pointer=pointer,
            equals=equals,
            contains=contains,
            exists=exists,
        )

        hosted_agent_test_expect.additional_properties = d
        return hosted_agent_test_expect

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
