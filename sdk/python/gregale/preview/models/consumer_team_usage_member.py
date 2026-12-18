from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.consumer_team_usage_member_role import ConsumerTeamUsageMemberRole, check_consumer_team_usage_member_role
from ..types import UNSET, Unset

T = TypeVar("T", bound="ConsumerTeamUsageMember")


@_attrs_define
class ConsumerTeamUsageMember:
    """One member's share of the team's usage."""

    member_id: str
    role: ConsumerTeamUsageMemberRole
    requests: int
    errors: int
    billable_units: int
    email: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        member_id = self.member_id

        role: str = self.role

        requests = self.requests

        errors = self.errors

        billable_units = self.billable_units

        email = self.email

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "member_id": member_id,
                "role": role,
                "requests": requests,
                "errors": errors,
                "billable_units": billable_units,
            }
        )
        if email is not UNSET:
            field_dict["email"] = email

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        member_id = d.pop("member_id")

        role = check_consumer_team_usage_member_role(d.pop("role"))

        requests = d.pop("requests")

        errors = d.pop("errors")

        billable_units = d.pop("billable_units")

        email = d.pop("email", UNSET)

        consumer_team_usage_member = cls(
            member_id=member_id,
            role=role,
            requests=requests,
            errors=errors,
            billable_units=billable_units,
            email=email,
        )

        consumer_team_usage_member.additional_properties = d
        return consumer_team_usage_member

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
