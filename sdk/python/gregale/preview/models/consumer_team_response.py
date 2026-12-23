from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.consumer_team_response_your_role import (
    ConsumerTeamResponseYourRole,
    check_consumer_team_response_your_role,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.consumer_team_member import ConsumerTeamMember


T = TypeVar("T", bound="ConsumerTeamResponse")


@_attrs_define
class ConsumerTeamResponse:
    """A consumer team, its seats, and the caller's own member."""

    members: list[ConsumerTeamMember]
    seats: int
    """Seats the current plan allows."""
    seats_used: int
    """Active members plus unexpired invites."""
    you: str
    """The caller's member ID."""
    your_role: ConsumerTeamResponseYourRole
    page_url: str | Unset = UNSET
    """A one-hour signed link to the hosted team page; owner and admins only."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        members = []
        for members_item_data in self.members:
            members_item = members_item_data.to_dict()
            members.append(members_item)

        seats = self.seats

        seats_used = self.seats_used

        you = self.you

        your_role: str = self.your_role

        page_url = self.page_url

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "members": members,
                "seats": seats,
                "seats_used": seats_used,
                "you": you,
                "your_role": your_role,
            }
        )
        if page_url is not UNSET:
            field_dict["page_url"] = page_url

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.consumer_team_member import ConsumerTeamMember

        d = dict(src_dict)
        members = []
        _members = d.pop("members")
        for members_item_data in _members:
            members_item = ConsumerTeamMember.from_dict(members_item_data)

            members.append(members_item)

        seats = d.pop("seats")

        seats_used = d.pop("seats_used")

        you = d.pop("you")

        your_role = check_consumer_team_response_your_role(d.pop("your_role"))

        page_url = d.pop("page_url", UNSET)

        consumer_team_response = cls(
            members=members,
            seats=seats,
            seats_used=seats_used,
            you=you,
            your_role=your_role,
            page_url=page_url,
        )

        consumer_team_response.additional_properties = d
        return consumer_team_response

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
