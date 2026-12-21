from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.consumer_team_member import ConsumerTeamMember


T = TypeVar("T", bound="JoinConsumerTeamResponse")


@_attrs_define
class JoinConsumerTeamResponse:
    """The new member and, on key APIs, their first key, shown once."""

    member: ConsumerTeamMember
    """One member of a consumer team."""
    key: str | Unset = UNSET
    key_id: str | Unset = UNSET
    oauth: bool | Unset = UNSET
    """True when the invitee joins by signing in with OAuth instead."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        member = self.member.to_dict()

        key = self.key

        key_id = self.key_id

        oauth = self.oauth

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "member": member,
            }
        )
        if key is not UNSET:
            field_dict["key"] = key
        if key_id is not UNSET:
            field_dict["key_id"] = key_id
        if oauth is not UNSET:
            field_dict["oauth"] = oauth

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.consumer_team_member import ConsumerTeamMember

        d = dict(src_dict)
        member = ConsumerTeamMember.from_dict(d.pop("member"))

        key = d.pop("key", UNSET)

        key_id = d.pop("key_id", UNSET)

        oauth = d.pop("oauth", UNSET)

        join_consumer_team_response = cls(
            member=member,
            key=key,
            key_id=key_id,
            oauth=oauth,
        )

        join_consumer_team_response.additional_properties = d
        return join_consumer_team_response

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
