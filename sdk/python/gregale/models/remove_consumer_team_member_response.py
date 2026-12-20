from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.consumer_team_member import ConsumerTeamMember


T = TypeVar("T", bound="RemoveConsumerTeamMemberResponse")


@_attrs_define
class RemoveConsumerTeamMemberResponse:
    """The removed member and how many of their keys were revoked."""

    member: ConsumerTeamMember
    """One member of a consumer team."""
    keys_revoked: int
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        member = self.member.to_dict()

        keys_revoked = self.keys_revoked

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "member": member,
                "keys_revoked": keys_revoked,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.consumer_team_member import ConsumerTeamMember

        d = dict(src_dict)
        member = ConsumerTeamMember.from_dict(d.pop("member"))

        keys_revoked = d.pop("keys_revoked")

        remove_consumer_team_member_response = cls(
            member=member,
            keys_revoked=keys_revoked,
        )

        remove_consumer_team_member_response.additional_properties = d
        return remove_consumer_team_member_response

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
