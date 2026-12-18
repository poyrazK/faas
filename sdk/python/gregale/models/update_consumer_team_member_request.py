from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.update_consumer_team_member_request_role import (
    UpdateConsumerTeamMemberRequestRole,
    check_update_consumer_team_member_request_role,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="UpdateConsumerTeamMemberRequest")


@_attrs_define
class UpdateConsumerTeamMemberRequest:
    """Changes a member below owner; omitted fields stay."""

    role: UpdateConsumerTeamMemberRequestRole | Unset = UNSET
    monthly_unit_cap: int | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        role: str | Unset = UNSET
        if not isinstance(self.role, Unset):
            role = self.role

        monthly_unit_cap = self.monthly_unit_cap

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update({})
        if role is not UNSET:
            field_dict["role"] = role
        if monthly_unit_cap is not UNSET:
            field_dict["monthly_unit_cap"] = monthly_unit_cap

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        _role = d.pop("role", UNSET)
        role: UpdateConsumerTeamMemberRequestRole | Unset
        if isinstance(_role, Unset):
            role = UNSET
        else:
            role = check_update_consumer_team_member_request_role(_role)

        monthly_unit_cap = d.pop("monthly_unit_cap", UNSET)

        update_consumer_team_member_request = cls(
            role=role,
            monthly_unit_cap=monthly_unit_cap,
        )

        update_consumer_team_member_request.additional_properties = d
        return update_consumer_team_member_request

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
