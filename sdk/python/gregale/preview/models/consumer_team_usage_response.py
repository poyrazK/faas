from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.consumer_team_usage_member import ConsumerTeamUsageMember


T = TypeVar("T", bound="ConsumerTeamUsageResponse")


@_attrs_define
class ConsumerTeamUsageResponse:
    """Per-member usage over whole UTC months."""

    from_: datetime.datetime
    to: datetime.datetime
    members: list[ConsumerTeamUsageMember]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        from_ = self.from_.isoformat()

        to = self.to.isoformat()

        members = []
        for members_item_data in self.members:
            members_item = members_item_data.to_dict()
            members.append(members_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "from": from_,
                "to": to,
                "members": members,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.consumer_team_usage_member import ConsumerTeamUsageMember

        d = dict(src_dict)
        from_ = datetime.datetime.fromisoformat(d.pop("from"))

        to = datetime.datetime.fromisoformat(d.pop("to"))

        members = []
        _members = d.pop("members")
        for members_item_data in _members:
            members_item = ConsumerTeamUsageMember.from_dict(members_item_data)

            members.append(members_item)

        consumer_team_usage_response = cls(
            from_=from_,
            to=to,
            members=members,
        )

        consumer_team_usage_response.additional_properties = d
        return consumer_team_usage_response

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
