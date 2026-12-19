from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.consumer_team_member_role import ConsumerTeamMemberRole, check_consumer_team_member_role
from ..models.consumer_team_member_status import ConsumerTeamMemberStatus, check_consumer_team_member_status
from ..types import UNSET, Unset

T = TypeVar("T", bound="ConsumerTeamMember")


@_attrs_define
class ConsumerTeamMember:
    """One member of a consumer team."""

    id: str
    role: ConsumerTeamMemberRole
    status: ConsumerTeamMemberStatus
    monthly_unit_cap: int
    """The member's own cap inside the shared pool; 0 is none."""
    created_at: datetime.datetime
    email: str | Unset = UNSET
    invite_expires_at: datetime.datetime | Unset = UNSET
    joined_at: datetime.datetime | Unset = UNSET
    removed_at: datetime.datetime | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = self.id

        role: str = self.role

        status: str = self.status

        monthly_unit_cap = self.monthly_unit_cap

        created_at = self.created_at.isoformat()

        email = self.email

        invite_expires_at: str | Unset = UNSET
        if not isinstance(self.invite_expires_at, Unset):
            invite_expires_at = self.invite_expires_at.isoformat()

        joined_at: str | Unset = UNSET
        if not isinstance(self.joined_at, Unset):
            joined_at = self.joined_at.isoformat()

        removed_at: str | Unset = UNSET
        if not isinstance(self.removed_at, Unset):
            removed_at = self.removed_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "role": role,
                "status": status,
                "monthly_unit_cap": monthly_unit_cap,
                "created_at": created_at,
            }
        )
        if email is not UNSET:
            field_dict["email"] = email
        if invite_expires_at is not UNSET:
            field_dict["invite_expires_at"] = invite_expires_at
        if joined_at is not UNSET:
            field_dict["joined_at"] = joined_at
        if removed_at is not UNSET:
            field_dict["removed_at"] = removed_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        id = d.pop("id")

        role = check_consumer_team_member_role(d.pop("role"))

        status = check_consumer_team_member_status(d.pop("status"))

        monthly_unit_cap = d.pop("monthly_unit_cap")

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        email = d.pop("email", UNSET)

        _invite_expires_at = d.pop("invite_expires_at", UNSET)
        invite_expires_at: datetime.datetime | Unset
        if isinstance(_invite_expires_at, Unset):
            invite_expires_at = UNSET
        else:
            invite_expires_at = datetime.datetime.fromisoformat(_invite_expires_at)

        _joined_at = d.pop("joined_at", UNSET)
        joined_at: datetime.datetime | Unset
        if isinstance(_joined_at, Unset):
            joined_at = UNSET
        else:
            joined_at = datetime.datetime.fromisoformat(_joined_at)

        _removed_at = d.pop("removed_at", UNSET)
        removed_at: datetime.datetime | Unset
        if isinstance(_removed_at, Unset):
            removed_at = UNSET
        else:
            removed_at = datetime.datetime.fromisoformat(_removed_at)

        consumer_team_member = cls(
            id=id,
            role=role,
            status=status,
            monthly_unit_cap=monthly_unit_cap,
            created_at=created_at,
            email=email,
            invite_expires_at=invite_expires_at,
            joined_at=joined_at,
            removed_at=removed_at,
        )

        consumer_team_member.additional_properties = d
        return consumer_team_member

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
