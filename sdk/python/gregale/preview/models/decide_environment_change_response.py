from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.environment_change import EnvironmentChange


T = TypeVar("T", bound="DecideEnvironmentChangeResponse")


@_attrs_define
class DecideEnvironmentChangeResponse:
    """A held change after its decision."""

    change: EnvironmentChange
    """A change held in a protected project environment until an owner or admin of the organization decides it."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        change = self.change.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "change": change,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.environment_change import EnvironmentChange

        d = dict(src_dict)
        change = EnvironmentChange.from_dict(d.pop("change"))

        decide_environment_change_response = cls(
            change=change,
        )

        decide_environment_change_response.additional_properties = d
        return decide_environment_change_response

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
