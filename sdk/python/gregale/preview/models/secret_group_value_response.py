from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.secret_group_value import SecretGroupValue


T = TypeVar("T", bound="SecretGroupValueResponse")


@_attrs_define
class SecretGroupValueResponse:
    """A group key's metadata after a write."""

    group: str
    value: SecretGroupValue
    """Metadata of one key of a secret group. The value is write-only."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        group = self.group

        value = self.value.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "group": group,
                "value": value,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.secret_group_value import SecretGroupValue

        d = dict(src_dict)
        group = d.pop("group")

        value = SecretGroupValue.from_dict(d.pop("value"))

        secret_group_value_response = cls(
            group=group,
            value=value,
        )

        secret_group_value_response.additional_properties = d
        return secret_group_value_response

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
