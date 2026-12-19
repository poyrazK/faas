from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="DatabaseRestoreSwitchBinding")


@_attrs_define
class DatabaseRestoreSwitchBinding:
    """A database binding reviewed for the release environment that will receive the restored copy."""

    id: UUID
    environment_key: str
    access: str
    state: str
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        environment_key = self.environment_key

        access = self.access

        state = self.state

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "environment_key": environment_key,
                "access": access,
                "state": state,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        id = UUID(d.pop("id"))

        environment_key = d.pop("environment_key")

        access = d.pop("access")

        state = d.pop("state")

        database_restore_switch_binding = cls(
            id=id,
            environment_key=environment_key,
            access=access,
            state=state,
        )

        database_restore_switch_binding.additional_properties = d
        return database_restore_switch_binding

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
